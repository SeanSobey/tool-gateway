package pack_test

import (
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Tests of connection settings (decision D140): a pack declares
// them in connection.settings, a grammar's added flag names one, and a
// connection's settings object is checked against them.

const (
	sqlcmdGrammar  = "grammar/1.x.yaml"
	encryptFlag    = "      - { long: --encrypt-connection, short: -N, setting: encrypt }\n"
	encryptValues  = "      values: [default, mandatory, strict, optional, disable]\n"
	encryptDefault = "      default: default\n"
)

// TestConnectionSettingsLoader: a setting has a lower-case name, a
// description, two to sixteen plain values and a default among them, only
// in a CLI pack; an added flag that names one has no value of its own and
// names a declared setting; a declared setting no added flag names is
// refused.
func TestConnectionSettingsLoader(t *testing.T) {
	for _, c := range []struct {
		name  string
		edits []edit
		want  string
	}{
		{"a default that is not a value", []edit{{"", encryptDefault, "      default: required\n"}}, `"required" is not one of the values`},
		{"one value", []edit{{"", encryptValues, "      values: [default]\n"}}, "lists 2 to 16 values"},
		{"a value like a flag", []edit{{"", encryptValues, "      values: [default, --x]\n"}}, `"--x" must be 1 to 32 lower-case`},
		{"a value naming a file", []edit{{"", encryptValues, "      values: [default, \"@args\"]\n"}}, `"@args" must be`},
		{"a value with a space", []edit{{"", encryptValues, "      values: [default, \"a b\"]\n"}}, `"a b" must be`},
		{"a value with an equals sign", []edit{{"", encryptValues, "      values: [default, \"a=b\"]\n"}}, `"a=b" must be`},
		{"a value in capitals", []edit{{"", encryptValues, "      values: [default, Disable]\n"}}, `"Disable" must be`},
		{"a value twice", []edit{{"", encryptValues, "      values: [default, disable, disable]\n"}}, `"disable" is listed twice`},
		{"a bad name", []edit{{"", "    - name: encrypt\n", "    - name: Encrypt\n"}, {sqlcmdGrammar, encryptFlag, "      - { long: --encrypt-connection, short: -N, setting: Encrypt }\n"}}, `"Encrypt" must be 1 to 32 lower-case`},
		{"an unknown field", []edit{{"", encryptDefault, encryptDefault + "      flag: --x\n"}}, "flag"},
		{"an added flag naming an unknown setting", []edit{{sqlcmdGrammar, encryptFlag, "      - { long: --encrypt-connection, short: -N, setting: tls }\n"}}, `"tls" is not one of the pack's connection settings`},
		{"an added flag with a value and a setting", []edit{{sqlcmdGrammar, encryptFlag, "      - { long: --encrypt-connection, short: -N, setting: encrypt, value: disable }\n"}}, "takes value or setting, not both"},
		{"a setting no added flag names", []edit{{sqlcmdGrammar, encryptFlag, ""}}, `"encrypt" is not named by any added flag`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := sqlEdit(t, "sqlcmd", c.edits...); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	// A description that is only spaces.
	desc := "      description: >-\n        How sqlcmd encrypts its connection to the server (go-sqlcmd's\n        --encrypt-connection). default adds no flag: TLS for the login\n        only (none when the server says it cannot encrypt), with the\n        server's certificate trusted unchecked, then the session in clear.\n        optional: the same, the certificate checked. mandatory: the whole session encrypted, the certificate\n        checked. strict: TDS 8 strict encryption, the certificate checked.\n        disable: no TLS at all, so the login and the results cross the\n        network in clear; only for test servers that cannot speak TLS.\n"
	err := sqlEdit(t, "sqlcmd", edit{"", desc, "      description: \"  \"\n"})
	if err == nil || !strings.Contains(err.Error(), "description: is required") {
		t.Errorf("a blank description: %v", err)
	}
}

// TestConnectionSettingsShipped: the sqlcmd pack declares encrypt (default,
// which adds no flag, then go-sqlcmd's own mandatory, strict, optional and
// disable), its query adds
// --encrypt-connection from it, and a connection's settings are checked:
// only declared names, only string values among the setting's, and only a
// value that is not the default adds a flag.
func TestConnectionSettingsShipped(t *testing.T) {
	p, err := pack.Load("../../packs/sqlcmd")
	if err != nil {
		t.Fatal(err)
	}
	s := p.ConnectionSetting("encrypt")
	if s == nil || strings.Join(s.Values, ",") != "default,mandatory,strict,optional,disable" || s.Default != "default" || !p.HostRouted() {
		t.Fatalf("encrypt: %+v, host-routed %t", s, p.HostRouted())
	}
	g, _ := p.Grammar()
	if a := g.FindCommand("query").AddedFlag("-N"); a == nil || a.Setting != "encrypt" || a.Long != "--encrypt-connection" {
		t.Errorf("added flag -N: %+v", a)
	}
	for _, c := range []struct {
		raw  string
		want string // the flags' values, or the error's text
		ok   bool
	}{
		{``, "", true},
		{`{}`, "", true},
		{`{"encrypt":"default"}`, "", true},
		{`{"encrypt":"disable"}`, "encrypt=disable", true},
		{`{"encrypt":"optional"}`, "encrypt=optional", true},
		{`{"encrypt":"mandatory"}`, "encrypt=mandatory", true},
		{`{"encrypt":"strict"}`, "encrypt=strict", true},
		// go-sqlcmd's short forms and synonyms are not tg's values.
		{`{"encrypt":"m"}`, "takes one of", false},
		{`{"encrypt":"true"}`, "takes one of", false},
		{`{"encrypt":"Disable"}`, "takes one of default, mandatory, strict, optional, disable", false},
		{`{"encrypt":"disable "}`, "takes one of", false},
		{`{"encrypt":"--trust-server-certificate"}`, "takes one of", false},
		{`{"encrypt":true}`, "takes one of", false},
		{`{"encrypt":["disable"]}`, "takes one of", false},
		{`{"encrypt":null}`, "takes one of", false},
		{`{"tls":"off"}`, `has no connection setting "tls"; its settings are: encrypt`, false},
		{`{"encrypt":"disable","x":"y"}`, `has no connection setting "x"`, false},
		{`[]`, "must be a JSON object", false},
		{`"disable"`, "must be a JSON object", false},
		{`null`, "must be a JSON object", false},
	} {
		flags, err := p.SettingFlags([]byte(c.raw))
		if !c.ok {
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want an error with %q", c.raw, err, c.want)
			}
			continue
		}
		var got []string
		for k, v := range flags {
			got = append(got, k+"="+v)
		}
		if err != nil || strings.Join(got, ",") != c.want {
			t.Errorf("%s: %q %v, want %q", c.raw, got, err, c.want)
		}
	}
	// A pack with no settings takes none.
	glab, err := pack.Load("../../packs/glab")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := glab.CheckSettings([]byte(`{"encrypt":"disable"}`)); err == nil || !strings.Contains(err.Error(), "takes no connection settings") {
		t.Errorf("glab with a setting: %v", err)
	}
	if glab.HostRouted() {
		t.Error("glab is host-routed")
	}
}
