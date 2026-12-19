package pack_test

import (
	"strings"
	"testing"
)

// TestSideEffectFree (D153, D159): side_effect_free marks a write's dry-run
// switch, which exempts the request from approval. The loader takes it only
// on a bool flag of a CLI pack's write that the caller gives (not
// repeatable, forbidden, gateway_only or required), and refuses it on a
// read, an execute and a shared flag a read uses.
func TestSideEffectFree(t *testing.T) {
	draft := "{long: --draft, type: bool}"
	t.Run("on a write's bool flag", func(t *testing.T) {
		p, err := loadWritesWith(t, writesGrammar(t, [2]string{draft, "{long: --draft, type: bool, side_effect_free: true}"}))
		if err != nil {
			t.Fatalf("does not load: %v", err)
		}
		g, _ := p.Grammar()
		if f := g.FindCommand("mr create").FlagByLong("--draft"); f == nil || !f.SideEffectFree {
			t.Errorf("--draft: %+v", f)
		}
	})
	for _, tc := range []struct{ name, flag, want string }{
		{"on a string", "{long: --draft, type: string, side_effect_free: true}", "side_effect_free: marks a dry-run switch"},
		{"repeatable", "{long: --draft, type: bool, repeatable: true, side_effect_free: true}", "side_effect_free: marks a dry-run switch"},
		{"forbidden", "{long: --draft, type: bool, forbidden: No., side_effect_free: true}", "side_effect_free: marks a dry-run switch"},
		{"gateway_only", "{long: --draft, type: bool, gateway_only: true, side_effect_free: true}", "side_effect_free: marks a dry-run switch"},
		{"required", "{long: --draft, type: bool, required: true, side_effect_free: true}", "side_effect_free: marks a dry-run switch"},
		{"not a bool value", "{long: --draft, type: bool, side_effect_free: yes please}", "side_effect_free"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWritesWith(t, writesGrammar(t, [2]string{draft, tc.flag}))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	readCmd := "    operation: read\n    risk: low\n    target: {required: true, from: [flag:repo, hint:git_remote]}\n    flags:\n      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n"
	for _, op := range []string{"read", "execute"} {
		t.Run("on a command that is "+op, func(t *testing.T) {
			g := writesGrammar(t, [2]string{readCmd,
				"    operation: " + op + "\n    risk: low\n    target: {required: true, from: [flag:repo, hint:git_remote]}\n    flags:\n      - {long: --repo, short: -R, type: string, format: project-path, target: repository}\n      - {long: --dry-run, type: bool, side_effect_free: true}\n"})
			_, err := loadWritesWith(t, g)
			if err == nil || !strings.Contains(err.Error(), "commands[0]: flag --dry-run is side_effect_free, which only a write's flag may be") {
				t.Fatalf("got %v", err)
			}
		})
	}
	t.Run("a shared flag a read uses", func(t *testing.T) {
		g := writesGrammar(t,
			[2]string{"commands:\n", "shared_flags:\n  dry: {long: --dry-run, type: bool, side_effect_free: true}\ncommands:\n"},
			[2]string{"    target: {required: true, from: [flag:repo, hint:git_remote]}\n", "    target: {required: true, from: [flag:repo, hint:git_remote]}\n    use: [dry]\n"})
		_, err := loadWritesWith(t, g)
		if err == nil || !strings.Contains(err.Error(), "flag --dry-run is side_effect_free, which only a write's flag may be") {
			t.Fatalf("got %v", err)
		}
	})
}
