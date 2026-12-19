package core

import (
	"net/http"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Hints a refusal adds when the plain reason would read like a real denial
// but the fix is a known step.

// platformRuleHint is the line added to a refusal when the platform's
// policy has no rule at all for the pack: the platform policy written on
// the first start allows only the packs loaded then, so a pack added later
// is refused by the platform layer until a platform administrator adds a
// rule. Policy is never widened automatically; the line names the command. "" when the
// platform has no policy (a different reason) or has a rule for the pack.
func platformRuleHint(cl *call, packID string) string {
	plat := cl.layers.Platform
	if plat == nil {
		return ""
	}
	for i := range plat.Rules {
		if plat.Rules[i].Pack == packID {
			return ""
		}
	}
	return admin.PlatformRuleHint(packID)
}

// environmentsAllowing lists the labels of the tenant's environments in
// which the caller may use cmd, for a command asked about with no
// environment (tg catalog describe without --env): allow rules are often
// written per environment, so the command is refused with none but allowed
// with one. Nothing for a pack without environments. Each environment is
// resolved as a read with that --env would be.
func (c *Core) environmentsAllowing(r *http.Request, ps *packState, cmd *pack.Command, tenantID string) ([]string, error) {
	if !policy.HasEnvironments(ps.pack) {
		return nil, nil
	}
	var envs []*storage.Environment
	err := c.db.Read(r.Context(), func(tx storage.Tx) error {
		var err error
		envs, err = tx.Tenant(tenantID).AllEnvironments()
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range envs {
		if e.Status == storage.EnvironmentRetired {
			continue
		}
		cl, err := c.meCall(r, ps, e.Label)
		if err != nil {
			continue
		}
		g, _, _ := ps.grammarFor(cl.version)
		if found := g.FindCommand(cmd.Path); found != nil && c.allowedCommand(cl, ps, found) {
			out = append(out, e.Label)
		}
	}
	return out, nil
}

// allowedWith is the refusal text for a command allowed only with an
// environment.
func allowedWith(word, path string, labels []string) string {
	return "policy does not allow " + word + " " + path + " without an environment, because its allow rules are per environment: it is allowed with --env " +
		strings.Join(labels, ", ") + " (for example tg catalog describe " + word + " " + path + " --env " + labels[0] + ")"
}
