package sqlite

import (
	"fmt"
	"sort"
	"strings"
)

// rekeyGuards are the triggers that keep the rows naming an environment from
// changing: executions are append-only, a policy version's rules and
// whitelist entries and their environment lists are never changed, and a
// scope's environment and its list are fixed. RekeyEnvironments lifts them
// for its own statements and puts each back with the definition the
// database holds (the migration's text, as SQLite keeps it), before the
// transaction ends. Only the update guards: the re-key deletes nothing, and
// it never sets a scope's environments_listed (scope_environments_fixed).
var rekeyGuards = []string{"execution_no_update", "rule_no_update", "whitelist_entry_no_update", "scope_fixed",
	"rule_environment_no_update", "whitelist_entry_environment_no_update", "scope_environment_no_update"}

// rekeyTables are the tables whose environment_id refers to an environment:
// the legacy columns of rule, whitelist_entry and scope (kept, never
// written since migration 0010, but still moved), their environment lists,
// and command settings (D142).
var rekeyTables = []string{"connection", "execution", "rule", "whitelist_entry", "scope",
	"rule_environment", "whitelist_entry_environment", "scope_environment", "command_setting"}

// RekeyEnvironments gives environments new ids (D85). See
// storage.PlatformScope. This is the only code that drops the guard
// triggers (TestOnlyRekeyDropsGuards).
func (p *platform) RekeyEnvironments(newIDs map[string]string) error {
	if !p.t.write {
		return errorWriteInRead
	}
	if len(newIDs) == 0 {
		return nil
	}
	q := p.t.q
	// The definitions as the database holds them, to put back unchanged.
	defs := map[string]string{}
	for _, name := range rekeyGuards {
		var def string
		if err := q.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, name).Scan(&def); err != nil {
			return fmt.Errorf("reading trigger %s: %w", name, err)
		}
		defs[name] = def
	}
	// Foreign keys are checked at commit: the environment and the rows
	// naming it change in turn.
	if _, err := q.Exec(`PRAGMA defer_foreign_keys = ON`); err != nil {
		return err
	}
	for _, name := range rekeyGuards {
		if _, err := q.Exec(`DROP TRIGGER ` + name); err != nil {
			return fmt.Errorf("lifting %s: %w", name, err)
		}
	}
	olds := make([]string, 0, len(newIDs))
	for old := range newIDs {
		olds = append(olds, old)
	}
	sort.Strings(olds)
	for _, old := range olds {
		nu := newIDs[old]
		if err := one(p.t.exec(`UPDATE environment SET id = ? WHERE id = ?`, nu, old)); err != nil {
			return fmt.Errorf("environment %s: %w", old, err)
		}
		for _, table := range rekeyTables {
			if _, err := p.t.exec(`UPDATE `+table+` SET environment_id = ? WHERE environment_id = ?`, nu, old); err != nil {
				return fmt.Errorf("%s rows of environment %s: %w", table, old, err)
			}
		}
	}
	for _, name := range rekeyGuards {
		if _, err := q.Exec(defs[name]); err != nil {
			return fmt.Errorf("putting %s back: %w", name, err)
		}
	}
	// Every row that names an environment names one that exists. (Only the
	// environment references: a check of the whole file would also report
	// what an older database may hold elsewhere, which is not this change's.)
	var broken []string
	for _, table := range rekeyTables {
		rows, err := q.Query(`PRAGMA foreign_key_check(` + table + `)`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tbl, parent string
			var rowid, fkid any
			if err := rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
				rows.Close()
				return err
			}
			if parent == "environment" {
				broken = append(broken, fmt.Sprintf("%s row %v", tbl, rowid))
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	if len(broken) > 0 {
		return fmt.Errorf("re-keying environments would break foreign keys: %s", strings.Join(broken, "; "))
	}
	return nil
}
