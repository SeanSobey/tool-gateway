package sqlite

import "database/sql"

// Environment lists (D143, migration 0010). A rule, whitelist entry or scope
// is listed when its environments_listed marker is 1 or its legacy
// environment_id column is set (rows from before 0010, whose value the
// migration copied into a join row). A listed row reads with a non-nil
// EnvironmentIDs holding its join rows, in environment order; one with no
// join rows (only a hand-made row: writes refuse it) reads as a non-nil
// empty list, never as nil, so it can never mean every environment. An
// unlisted row reads nil. The legacy column's value itself is never read
// as an environment: the join rows are the list.

// listedOf is the start of a row's list: empty and non-nil when it is
// listed, nil otherwise.
func listedOf(listed bool, legacy string) []string {
	if listed || legacy != "" {
		return []string{}
	}
	return nil
}

// fillList adds a listed row's join rows; an unlisted row stays nil.
func fillList(list, got []string) []string {
	if list == nil {
		return nil
	}
	return append(list, got...)
}

// ownerOf is ownerWhere on a table alias, for statements that join a
// parent (p) and its join table (j). alias is always one of those
// constants, never input; the condition takes the owner twice.
func ownerOf(alias string) string {
	return `((? = '' AND ` + alias + `.tenant_id IS NULL) OR ` + alias + `.tenant_id = ?)`
}

// environmentListOrder orders a list's join rows as environments are
// listed: active first, each group by position (environmentOrder), on the
// environment joined as e.
const environmentListOrder = ` ORDER BY e.status <> 'active', e.position, e.id`

// environmentLists runs a query that returns (parent id, environment id)
// rows and groups the ids by parent, in the order the query gives.
func environmentLists(q *sql.Tx, query string, args ...any) (map[string][]string, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var parent, env string
		if err := rows.Scan(&parent, &env); err != nil {
			return nil, err
		}
		out[parent] = append(out[parent], env)
	}
	return out, rows.Err()
}
