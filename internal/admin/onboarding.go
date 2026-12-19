package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Guided onboarding (decisions D71, D72 and D73): one
// core API, under /tenants/{tenant_id}/onboarding, that `tg connect`
// and the admin UI's "Add connection" page both drive, so the two
// cannot drift. It reads the pack's onboarding block (pack-format.md
// section 12) and needs no pack-specific code.
//
//   - plan says what apply would do, writing nothing.
//   - apply runs the steps in order: the credential reference and the
//     connection (one transaction), the review of the default reads (a
//     platform administrator only; anyone else gets "blocked", D72: no
//     queue), enabling them, and the one tenant allow rule with the
//     whitelist picks (one policy version). Every step finds its natural
//     key first and reports "exists", so a rerun changes nothing that is
//     already there; the first step that fails stops the run, and the
//     later ones are "skipped". Each step goes through the same helper as
//     its admin route (newCredentialRef, insertConnection, reviewCommand,
//     switchCommand, writePolicyVersion), so the two check the same things
//     and write the same events; apply adds onboarding.apply.
//   - rotate names the reference and the variables whose secrets are to be
//     replaced; the secrets themselves go only through PUT
//     .../credentials/{id}/secrets/{variable}, never an onboarding body.
//   - targets and verify run a read of the pack through the core's normal
//     path as the person (decide, then run; RunRead), recorded in the
//     execution log under a session of client kind onboarding. verify
//     answers only the decision, exit code and timings; targets only the
//     value and label pairs it extracted. A run's output never leaves the
//     core.
//   - GET .../onboarding is the status of every pack's connections.

// The step ids, in order.
const (
	stepCredential = "credential"
	stepConnection = "connection"
	stepReview     = "review"
	stepEnable     = "enable"
	stepRule       = "rule"
	stepWhitelist  = "whitelist"
	stepVerify     = "verify"
)

// Step states. plan says what apply would do (create, exists,
// not_needed, blocked, needs_input); apply says what it did (created,
// exists, not_needed, needs_input, skipped, blocked, failed).
// blocked and needs_input do not stop a run; failed does.
const (
	stateCreate     = "create"
	stateCreated    = "created"
	stateExists     = "exists"
	stateNotNeeded  = "not_needed"
	stateNeedsInput = "needs_input"
	stateBlocked    = "blocked"
	stateSkipped    = "skipped"
	stateFailed     = "failed"
)

// Caps on what a target listing returns (D72).
const (
	MaxChoiceRunes = 200
	MaxChoices     = 500
	// ExpiringDays is how close to its expiry a secret is shown expiring.
	ExpiringDays = 14
	// maxPicks caps the whitelist picks of one apply.
	maxPicks = 100
)

// OnboardRead is a read onboarding asks the core to run as the caller, in
// the tenant: the command line as an agent would type it after tg (the
// pack's command word, the command's words, its fixed arguments and the
// target), and the connection's environment id ("" for none).
type OnboardRead struct {
	Args        []string
	Environment string
	// Output says the caller needs the run's standard output (a target
	// listing). It is handed back in OnboardReadResult.Stdout, which is
	// never serialised; a verify discards it.
	Output bool
}

// OnboardReadResult is what the core decided and ran for an OnboardRead.
// The execution record is written as for any request.
type OnboardReadResult struct {
	ExecutionID    string
	Decision       string
	DecisionSource string
	ExitCode       int
	// Ran says the backend started.
	Ran       bool
	Messages  []string
	GatewayMS float64
	BackendMS float64
	// Stdout is the run's standard output, only when Output was asked.
	// Never serialised, logged or returned: a target listing reads value
	// and label pairs out of it.
	Stdout []byte `json:"-"`
}

// targetPick is one whitelist pick: a target kind of the pack, a pattern
// (exact, or ending in "/*"; for kind org also "*@<domain>", D150; for a
// secondary kind "*" or one key, with its parent target), as for POST
// .../policy/whitelist.
type targetPick struct {
	Kind         string `json:"kind"`
	Pattern      string `json:"pattern"`
	ParentTarget string `json:"parent_target"`
}

// onboardingInput is what plan and apply take.
type onboardingInput struct {
	PackID      string `json:"pack_id"`
	Environment string `json:"environment"`
	// Host is the connection's upstream host; needed to create one.
	Host string `json:"host"`
	// Name is the connection's name; default <pack>, or <pack>-<env>.
	Name string `json:"name"`
	// Choice picks one of connection.credential.one_of's sets, by index.
	Choice *int `json:"choice"`
	// Provider and File say where a new reference's secrets are; the
	// default is the first provider the plan offers.
	Provider string  `json:"provider"`
	File     *string `json:"file"`
	// Variables are names the reference supplies beyond the required
	// ones: a name for each pattern of the chosen set (an instance's
	// DEMO_SVC_USERNAME and DEMO_SVC_PASSWORD), or an optional one.
	Variables []string `json:"variables"`
	// Reads are the default reads to review and enable; left out, all.
	Reads []string `json:"reads"`
	// Targets are the person's whitelist picks; none is ever preselected.
	Targets []targetPick `json:"targets"`
}

// applyBody is apply's body: the plan's input, the client and a reason.
type applyBody struct {
	onboardingInput
	// Via is the client: cli or ui.
	Via string `json:"via"`
	// HostImportUsed is what the client says: it filled a secret from the
	// person's own CLI login (the host import). Recorded as the
	// client's assertion; the core cannot check it.
	HostImportUsed bool   `json:"host_import_used"`
	Reason         string `json:"reason"`
}

// ---- views ----

// OnboardingStep is one step of a plan or an apply.
type OnboardingStep struct {
	ID        string  `json:"id"`
	State     string  `json:"state"`
	Detail    string  `json:"detail"`
	ErrorCode *string `json:"error_code"`
}

// OnboardingHelp is the pack's credential help for the core's mode. Link
// has <host> filled; it is null when the link needs a host that is not
// known yet (LinkNeedsHost).
type OnboardingHelp struct {
	Text          string  `json:"text"`
	Link          *string `json:"link"`
	LinkNeedsHost bool    `json:"link_needs_host"`
}

// OnboardingProvider is a provider onboarding offers for a new reference.
type OnboardingProvider struct {
	Provider string `json:"provider"`
	Default  bool   `json:"default"`
}

// OnboardingVariable is one variable the mode asks for, with its prompt.
// Choice is the one_of set it belongs to, null for one every set needs.
type OnboardingVariable struct {
	Name     *string `json:"name"`
	Pattern  *string `json:"pattern"`
	Prompt   string  `json:"prompt"`
	Required bool    `json:"required"`
	Choice   *int    `json:"choice"`
}

// OnboardingChoice is one set of connection.credential.one_of.
type OnboardingChoice struct {
	Index     int      `json:"index"`
	Label     string   `json:"label"`
	Variables []string `json:"variables"`
}

// HostImportView is the executable data the client needs to run the host
// import on the person's machine (D72: the client does not load packs).
type HostImportView struct {
	Variable   string            `json:"variable"`
	Args       []string          `json:"args"`
	Value      string            `json:"value"`
	Answers    map[string]string `json:"answers"`
	Executable HostExecutable    `json:"executable"`
	// ClientOnly: the core never runs it (B5).
	ClientOnly bool `json:"client_only"`
}

// HostExecutable is the pack's executable block, as the client starts it.
type HostExecutable struct {
	Windows string          `json:"windows"`
	Linux   string          `json:"linux"`
	Script  HostScripts     `json:"script"`
	Java    *HostJavaLaunch `json:"java"`
}

// HostScripts are the entry scripts per platform, null where none.
type HostScripts struct {
	Windows *HostScript `json:"windows"`
	Linux   *HostScript `json:"linux"`
}

// HostScript is an entry script: the interpreter and the script's path,
// relative to the wrapper's folder.
type HostScript struct {
	Interpreter string `json:"interpreter"`
	Path        string `json:"path"`
}

// HostJavaLaunch is a Java launch form (D61).
type HostJavaLaunch struct {
	WrapperDir string `json:"wrapper_dir"`
	ClassPath  string `json:"class_path"`
	MainClass  string `json:"main_class"`
}

// OnboardingReadView is one default read and what apply would do with it:
// enabled, will_enable, will_review (the caller is a platform
// administrator), needs_review, or unavailable.
type OnboardingReadView struct {
	Path     string `json:"path"`
	State    string `json:"state"`
	FreeForm bool   `json:"free_form"`
}

// OnboardingTargetKind is one target kind of the pack: whether the
// connection's host is it, whether a read lists it, and the tenant's
// whitelist patterns for it in the environment.
type OnboardingTargetKind struct {
	Kind             string   `json:"kind"`
	Level            string   `json:"level"`
	ParentKind       *string  `json:"parent_kind"`
	ConnectionHost   bool     `json:"connection_host"`
	Listable         bool     `json:"listable"`
	WhitelistEntries []string `json:"whitelist_entries"`
}

// OnboardingPlan is what apply would do, and what the person must supply.
type OnboardingPlan struct {
	PackID              string                 `json:"pack_id"`
	Mode                string                 `json:"mode"`
	EnvironmentID       *string                `json:"environment_id"`
	Environment         *string                `json:"environment"`
	Available           bool                   `json:"available"`
	UnavailableReason   *string                `json:"unavailable_reason"`
	Setup               *string                `json:"setup"`
	HostExample         *string                `json:"host_example"`
	Help                *OnboardingHelp        `json:"help"`
	Providers           []OnboardingProvider   `json:"providers"`
	Variables           []OnboardingVariable   `json:"variables"`
	Choices             []OnboardingChoice     `json:"choices"`
	Choice              *int                   `json:"choice"`
	SuggestedExpiryDays *int                   `json:"suggested_expiry_days"`
	HostImport          *HostImportView        `json:"host_import"`
	ConnectionID        *string                `json:"connection_id"`
	Steps               []OnboardingStep       `json:"steps"`
	Reads               []OnboardingReadView   `json:"reads"`
	TargetKinds         []OnboardingTargetKind `json:"target_kinds"`
}

// OnboardingResult is what apply did.
type OnboardingResult struct {
	RunID               string           `json:"run_id"`
	PackID              string           `json:"pack_id"`
	EnvironmentID       *string          `json:"environment_id"`
	Outcome             string           `json:"outcome"`
	Steps               []OnboardingStep `json:"steps"`
	CredentialRefID     *string          `json:"credential_ref_id"`
	ConnectionID        *string          `json:"connection_id"`
	PolicyVersionNumber *int             `json:"policy_version_number"`
	SecretsNeeded       []string         `json:"secrets_needed"`
	Next                string           `json:"next"`
}

// OnboardingRotation names the reference whose secrets rotate replaces.
type OnboardingRotation struct {
	PackID              string     `json:"pack_id"`
	EnvironmentID       *string    `json:"environment_id"`
	ConnectionID        string     `json:"connection_id"`
	CredentialRefID     string     `json:"credential_ref_id"`
	Provider            string     `json:"provider"`
	Variables           []string   `json:"variables"`
	RotatedAt           *time.Time `json:"rotated_at"`
	ExpiresAt           *time.Time `json:"expires_at"`
	SuggestedExpiryDays *int       `json:"suggested_expiry_days"`
	Next                string     `json:"next"`
}

// OnboardingVerifyResult is the verify read's outcome: healthy, failing,
// configuration_gap (policy, the whitelist, a setting or the gateway
// refused it, so the backend was not asked), limited, or needs_targets.
type OnboardingVerifyResult struct {
	PackID         string   `json:"pack_id"`
	EnvironmentID  *string  `json:"environment_id"`
	ConnectionID   string   `json:"connection_id"`
	Outcome        string   `json:"outcome"`
	NeedsKind      *string  `json:"needs_kind"`
	Target         *string  `json:"target"`
	ExecutionID    *string  `json:"execution_id"`
	Decision       *string  `json:"decision"`
	DecisionSource *string  `json:"decision_source"`
	ExitCode       *int     `json:"exit_code"`
	GatewayMS      *float64 `json:"gateway_ms"`
	BackendMS      *float64 `json:"backend_ms"`
	Health         string   `json:"health"`
	Messages       []string `json:"messages"`
}

// TargetChoice is one value a listing offers, and what the person sees.
type TargetChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// OnboardingTargets is a target listing: only the extracted pairs, capped.
type OnboardingTargets struct {
	PackID         string         `json:"pack_id"`
	EnvironmentID  *string        `json:"environment_id"`
	ConnectionID   string         `json:"connection_id"`
	Kind           string         `json:"kind"`
	Outcome        string         `json:"outcome"`
	NeedsKind      *string        `json:"needs_kind"`
	ParentTarget   *string        `json:"parent_target"`
	Choices        []TargetChoice `json:"choices"`
	Truncated      bool           `json:"truncated"`
	Skipped        int            `json:"skipped"`
	ExecutionID    *string        `json:"execution_id"`
	Decision       *string        `json:"decision"`
	DecisionSource *string        `json:"decision_source"`
	ExitCode       *int           `json:"exit_code"`
	GatewayMS      *float64       `json:"gateway_ms"`
	BackendMS      *float64       `json:"backend_ms"`
	Messages       []string       `json:"messages"`
}

// OnboardingStatus is where one pack's connection in one environment
// stands. Host is the connection's upstream host, null when there is none:
// a host-routed pack's environment may have several, one per host
// (host-target routing).
type OnboardingStatus struct {
	PackID           string     `json:"pack_id"`
	EnvironmentID    *string    `json:"environment_id"`
	Environment      *string    `json:"environment"`
	State            string     `json:"state"`
	NextStep         string     `json:"next_step"`
	ConnectionID     *string    `json:"connection_id"`
	Host             *string    `json:"host"`
	CredentialRefID  *string    `json:"credential_ref_id"`
	Provider         *string    `json:"provider"`
	RotatedAt        *time.Time `json:"rotated_at"`
	ExpiresAt        *time.Time `json:"expires_at"`
	ExpiryState      string     `json:"expiry_state"`
	SecretAgeDays    *int       `json:"secret_age_days"`
	LastVerifyAt     *time.Time `json:"last_verify_at"`
	LastHealthStatus *string    `json:"last_health_status"`
}

// OnboardingStatusList is the status of every pack with an onboarding
// block: one item per active connection, and one not_started item for a
// pack with none. It is never paged (at most packs times environments).
type OnboardingStatusList struct {
	Items []OnboardingStatus `json:"items"`
}

// ---- the onboarding of one pack ----

// onboarding is one pack's onboarding as a request resolved it.
type onboarding struct {
	pk      *pack.Pack
	ob      *pack.Onboarding
	mode    string
	envID   string
	envName string
	host    string
	reads   []string
	picks   []targetPick
	// envNeeded lists the tenant's environments when the pack has
	// environments and none was given: plan says so, and apply refuses,
	// so no environment-less rule or entry is written (D72: the rule is
	// per environment; one without would hold in every environment).
	// envRequired is set with it, and alone when the core has no
	// environment at all (D83).
	envNeeded   []string
	envRequired bool
}

// errCode reads the code and message of an error a step may fail with,
// and reports whether it is one (anything else is the gateway's own
// failure, a 500). A storage conflict is a connection name in use in the
// connection step, and in any other step a change made at the same time
// (step_conflict, naming the step).
func errCode(err error, stepID string) (string, string, bool) {
	var e *apiError
	var rf *Refusal
	switch {
	case errors.As(err, &e):
		return e.code, e.message, true
	case errors.As(err, &rf):
		return rf.Code, rf.Message, true
	case errors.Is(err, storage.ErrConflict) && stepID == stepConnection:
		return "name_taken", "the tenant already has a connection with that name; give another name", true
	case errors.Is(err, storage.ErrConflict):
		return "step_conflict", "the " + stepID + " step conflicted with a change made at the same time; apply again", true
	}
	return "", "", false
}

// mode is the core's mode as config.yaml names it.
func (a *API) mode() string {
	if a.docker {
		return pack.ModeDocker
	}
	return pack.ModeLocal
}

// resolve checks what plan and apply were given, before anything is read
// or written: the pack and its block, the environment, the host, the
// reads and the picks.
func (a *API) resolveOnboarding(req *request, in *onboardingInput) (*onboarding, error) {
	pk := a.packs[in.PackID]
	if pk == nil {
		return nil, errf(http.StatusUnprocessableEntity, "unknown_pack", "no pack %q is loaded", printable(in.PackID))
	}
	if pk.Onboarding == nil {
		return nil, errf(http.StatusUnprocessableEntity, "no_onboarding", "pack %s has no onboarding block; set it up with tg admin connection add", pk.ID)
	}
	o := &onboarding{pk: pk, ob: pk.Onboarding, mode: a.mode()}
	var err error
	if o.envID, o.envName, err = a.onboardingEnvironment(req, pk, in.Environment); err != nil {
		return nil, err
	}
	if in.Environment == "" && policy.HasEnvironments(pk) {
		o.envRequired = true
		if o.envNeeded, err = a.environmentNames(req); err != nil {
			return nil, err
		}
	}
	if in.Host != "" {
		if !config.HostRe.MatchString(in.Host) {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_upstream", "host must be a host name with an optional port, with no scheme or path")
		}
		o.host = in.Host
	}
	if in.Reads == nil {
		o.reads = append([]string(nil), o.ob.DefaultReads...)
	} else {
		seen := map[string]bool{}
		for _, r := range in.Reads {
			if !slices.Contains(o.ob.DefaultReads, r) || seen[r] {
				return nil, errf(http.StatusUnprocessableEntity, "invalid_reads", "reads lists each of pack %s's default reads at most once (%s); %q is not one, or is listed twice",
					pk.ID, strings.Join(o.ob.DefaultReads, ", "), printable(r))
			}
			seen[r] = true
			o.reads = append(o.reads, r)
		}
	}
	// D96: every read is a read onboarding may enable in every grammar of
	// the pack, checked here, before plan reads or apply writes anything, so
	// a block that names anything else fails the whole run with nothing
	// written. The loader refuses such a block; this does not rely on it.
	for _, r := range o.reads {
		if err := safeOnboardingRead(pk, r); err != nil {
			return nil, err
		}
	}
	if len(in.Targets) > maxPicks {
		return nil, errf(http.StatusUnprocessableEntity, "too_many_targets", "at most %d whitelist picks in one apply", maxPicks)
	}
	for _, t := range in.Targets {
		if !policy.HasTargetKind(pk, t.Kind) {
			return nil, errf(http.StatusUnprocessableEntity, "unknown_target_kind", "pack %s has no target kind %q", pk.ID, printable(t.Kind))
		}
		// The same pattern rules as POST .../policy/whitelist: no bare "*"
		// for a primary kind (D72), "*" or one key for a secondary one.
		if err := checkTargetLevel(pk, t.Kind, t.ParentTarget, t.Pattern); err != nil {
			return nil, err
		}
		if !slices.Contains(o.picks, t) {
			o.picks = append(o.picks, t)
		}
	}
	return o, nil
}

// safeOnboardingRead refuses a read the pack's onboarding block names that
// is missing from one of the pack's grammars (409 command_not_found), or is
// not a read, prints a credential (B5) or reads the caller's working folder
// in one (409 operation_not_available). A grammar that is not loaded, or a
// pack with none, is refused too (409 command_not_found): the read cannot be
// shown to be safe.
func safeOnboardingRead(pk *pack.Pack, path string) error {
	if len(pk.Grammars) == 0 {
		return errf(http.StatusConflict, "command_not_found", "%s %s, a default read of the pack's onboarding block, cannot be checked: the pack has no grammar", pk.ID, printable(path))
	}
	for _, ref := range pk.Grammars {
		if ref.Grammar == nil {
			return errf(http.StatusConflict, "command_not_found", "%s %s, a default read of the pack's onboarding block, cannot be checked: %s is not loaded", pk.ID, printable(path), ref.File)
		}
		cmd := ref.Grammar.FindCommand(path)
		switch {
		case cmd == nil:
			return errf(http.StatusConflict, "command_not_found", "%s %s, a default read of the pack's onboarding block, is not in %s", pk.ID, printable(path), ref.File)
		case cmd.Operation != "read" || cmd.ExposesCredentials || cmd.NeedsLocalFiles:
			return errf(http.StatusConflict, "operation_not_available", "%s %s, a default read of the pack's onboarding block, is not a read onboarding may enable (a read that never prints a credential or reads the caller's working folder)", pk.ID, printable(path))
		}
	}
	return nil
}

// environmentNames lists the labels of the tenant's active environments.
func (a *API) environmentNames(req *request) ([]string, error) {
	var names []string
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		envs, err := tx.Tenant(req.tenant.ID).Environments()
		for _, e := range envs {
			names = append(names, e.Label)
		}
		return err
	})
	sort.Strings(names)
	return names, err
}

// environmentRequired is the error for a pack with environments onboarded
// without one, which says how to get one on a core that has none.
func environmentRequired(o *onboarding) error {
	if len(o.envNeeded) == 0 {
		return errf(http.StatusUnprocessableEntity, "environment_required", "pack %s has environments, and its allow rule and whitelist entries are per environment, but this core has no environments yet: %s",
			o.pk.ID, NoEnvironmentsHint)
	}
	return errf(http.StatusUnprocessableEntity, "environment_required", "pack %s has environments, and its allow rule and whitelist entries are per environment: give environment, one of %s",
		o.pk.ID, strings.Join(o.envNeeded, ", "))
}

// onboardingEnvironment resolves an environment name or id for a pack.
func (a *API) onboardingEnvironment(req *request, pk *pack.Pack, ref string) (string, string, error) {
	if ref == "" {
		return "", "", nil
	}
	if !policy.HasEnvironments(pk) {
		return "", "", errf(http.StatusUnprocessableEntity, "environment_not_applicable", "pack %s has no environments", pk.ID)
	}
	var found *storage.Environment
	var all []*storage.Environment
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		var err error
		all, err = tx.Tenant(req.tenant.ID).AllEnvironments()
		found = FindEnvironment(all, ref)
		return err
	})
	if err != nil {
		return "", "", err
	}
	if found == nil {
		return "", "", unknownEnvironment(all, ref)
	}
	return found.ID, found.Label, nil
}

// credNeed is what a connection's credential reference must supply in the
// core's mode.
type credNeed struct {
	// none: the host provider (local mode, a CLI pack without credential
	// variables: the developer's own login).
	none bool
	// required are the names the reference must supply, optional the
	// names it may also supply; patterns are the chosen set's patterns, of
	// which the person names at least one instance.
	required, optional []string
	patterns           []pack.VariablePattern
	// sets is the number of one_of sets; choice the chosen one, -1 none.
	sets, choice int
}

// credentialNeed works out the reference a connection needs, for a choice
// (nil: not given).
func credentialNeed(pk *pack.Pack, docker bool, choice *int) (credNeed, error) {
	cr := pk.Connection.Credential
	n := credNeed{sets: len(cr.OneOf), choice: -1}
	if choice != nil && (n.sets == 0 || *choice < 0 || *choice >= n.sets) {
		if n.sets == 0 {
			return n, errf(http.StatusUnprocessableEntity, "invalid_choice", "pack %s takes one login, so it takes no choice", pk.ID)
		}
		return n, errf(http.StatusUnprocessableEntity, "invalid_choice", "choice is the index of one of pack %s's %d credential sets, from 0", pk.ID, n.sets)
	}
	switch {
	case pk.HasCredentialVariables():
		n.required = append(n.required, cr.Variables...)
		n.optional = append(n.optional, cr.OptionalVariables...)
		switch {
		case choice != nil:
			n.choice = *choice
		case n.sets == 1:
			n.choice = 0
		}
		if n.choice >= 0 {
			n.required = append(n.required, cr.OneOf[n.choice].Variables...)
			n.patterns = cr.OneOf[n.choice].VariablePatterns
		}
	case !docker:
		n.none = true
	default:
		n.required = pk.ContainerRequired()
		if pk.ImportSecret() == "" {
			n.optional = cr.Isolated.OptionalEnv
		}
	}
	return n, nil
}

// patternHas reports whether a pattern matches a name: longer than its
// prefix and suffix together, starting and ending with them.
func patternHas(vp pack.VariablePattern, name string) bool {
	return len(name) > len(vp.Prefix)+len(vp.Suffix) && strings.HasPrefix(name, vp.Prefix) && strings.HasSuffix(name, vp.Suffix)
}

// setOf is the one_of set a reference's variables belong to, or -1.
func setOf(pk *pack.Pack, vars []string) int {
	cr := pk.Connection.Credential
	for i, s := range cr.OneOf {
		all := len(vars) > 0
		for _, v := range vars {
			in := slices.Contains(cr.Variables, v) || slices.Contains(s.Variables, v)
			for _, vp := range append(append([]pack.VariablePattern(nil), cr.VariablePatterns...), s.VariablePatterns...) {
				in = in || patternHas(vp, v)
			}
			all = all && in
		}
		if all {
			return i
		}
	}
	return -1
}

// referenceVariables is the variables a new reference supplies: the
// required ones and the extra names given, each checked against what the
// pack takes in the mode. A set with patterns needs at least one name.
func referenceVariables(pk *pack.Pack, docker bool, n credNeed, extra []string) ([]string, error) {
	out := append([]string(nil), n.required...)
	named := false
	for _, v := range extra {
		if !credential.VariableRe.MatchString(v) || len(v) > 128 {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_variables", "%q is not a variable name (capitals, digits and _, not starting with a digit)", printable(v))
		}
		ok := slices.Contains(n.optional, v)
		for _, vp := range n.patterns {
			if patternHas(vp, v) {
				ok, named = true, true
			}
		}
		if pk.HasCredentialVariables() {
			for _, vp := range pk.Connection.Credential.VariablePatterns {
				ok = ok || patternHas(vp, v)
			}
		}
		if !ok {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_variables", "pack %s does not take %s here (in %s mode, with the credential set chosen)", pk.ID, v, modeName(docker))
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	if len(n.patterns) > 0 && !named {
		var pats []string
		for _, vp := range n.patterns {
			pats = append(pats, vp.Prefix+"<NAME>"+vp.Suffix)
		}
		return nil, errf(http.StatusUnprocessableEntity, "variables_required", "the chosen credential set is named per instance: give variables, one name per pattern %s for each (the same <NAME> in each)", strings.Join(pats, " and "))
	}
	if err := checkVariables(out); err != nil {
		return nil, err
	}
	if why := pk.OneOfProblem(out); why != "" {
		return nil, errf(http.StatusUnprocessableEntity, "credential_not_applicable", "the reference would not serve a %s connection: %s", pk.ID, why)
	}
	sort.Strings(out)
	return out, nil
}

func modeName(docker bool) string {
	if docker {
		return pack.ModeDocker
	}
	return pack.ModeLocal
}

// offeredProviders are the providers onboarding offers for a new reference,
// the default first (D72): in docker mode volume_store, in local mode
// os_store where the machine has a store the gateway can use (Windows) and
// config.yaml does not switch it off (credentials.offer_os_store: false);
// env_file in either only when config.yaml lists credentials.env_file_dirs.
func (a *API) offeredProviders() []string {
	var out []string
	switch {
	case a.docker && a.volume != nil:
		out = append(out, storage.ProviderVolumeStore)
	case !a.docker && a.osStore && !a.osStoreOff:
		out = append(out, storage.ProviderOSStore)
	}
	if len(a.envFileDirs) > 0 {
		out = append(out, storage.ProviderEnvFile)
	}
	return out
}

// availability says whether onboarding can set the pack up on this core,
// and if not, why, and the set-up step that would make it possible. In
// local mode a pack whose connection exists (existing) is available
// whatever is offered for a new reference: its reference is already there
// (an os_store one keeps working when the switch is off).
func (a *API) availability(pk *pack.Pack, n credNeed, existing bool) (bool, string, string) {
	if a.docker {
		if why := pk.ContainerProblem(); why != "" {
			return false, why, ""
		}
	}
	// A pack whose credential variables are all optional (D126) can be set
	// up without a store: the person goes without them.
	if n.none || len(a.offeredProviders()) > 0 || (existing && !a.docker) || pk.RequiresNoCredential() {
		return true, "", ""
	}
	if a.docker {
		return false, "this core in a container has no volume store and config.yaml lists no credentials.env_file_dirs, so it has nowhere to keep the secrets", ""
	}
	envFiles := "list a folder under credentials.env_file_dirs in config.yaml, put an env file there with the secrets this pack needs, restart the core, and set it up again choosing that env file"
	if a.osStore && a.osStoreOff {
		return false, fmt.Sprintf("pack %s needs secrets, and this core's config.yaml switches the Windows Credential Manager off for set-up (credentials.offer_os_store: false) and lists no credentials.env_file_dirs", pk.ID),
			envFiles + "; or remove credentials.offer_os_store: false and restart the core"
	}
	return false, fmt.Sprintf("pack %s needs secrets, and this machine has no credential store the gateway can use (os_store is the Windows Credential Manager) and config.yaml lists no credentials.env_file_dirs", pk.ID),
		envFiles
}

// situation is what the database holds for one pack's onboarding in one
// environment, read in one transaction.
type situation struct {
	conn     *storage.Connection
	cred     *storage.CredentialRef
	version  *storage.BackendVersion
	set      *storage.PolicySet
	cmds     map[string]*storage.Command
	settings map[string]bool
	// hosts, for a pack whose connection host is a target (host-target
	// routing), are the hosts of the environment's active connections,
	// sorted, when the one meant could not be told: no host was given and
	// there are several. conn is then nil.
	hosts []string
	// envConns are the environment's active connections of a host-routed
	// pack, whichever host they are on.
	envConns []*storage.Connection
	// platformMissing says the platform has a policy with no rule at all
	// for the pack, so the platform layer refuses every command of it
	// (PlatformRuleHint).
	platformMissing bool
}

// readSituation reads one pack's onboarding situation in one environment.
// The connection is the environment's active one; for a pack whose
// connection host is a target (host-target routing), which may have
// several, the one on host (case aside): none when host is another (a new
// connection is made for it), and none, with hosts set, when host is
// empty and there are several.
func readSituation(tx storage.Tx, tenantID string, pk *pack.Pack, envID, host string) (*situation, error) {
	p, ts := tx.Platform(), tx.Tenant(tenantID)
	s := &situation{cmds: map[string]*storage.Command{}, settings: map[string]bool{}}
	conns, err := ts.ActiveConnections(pk.ID, envID)
	if err != nil {
		return nil, err
	}
	if pk.HostRouted() && len(conns) > 0 {
		s.envConns = conns
		var on []*storage.Connection
		for _, c := range conns {
			if host == "" || strings.EqualFold(c.UpstreamURL, host) {
				on = append(on, c)
			}
		}
		if host == "" && len(on) > 1 {
			for _, c := range on {
				s.hosts = append(s.hosts, strings.ToLower(c.UpstreamURL))
			}
			sort.Strings(s.hosts)
			on = nil
		}
		conns = on
	}
	if len(conns) > 0 {
		s.conn = conns[0]
		if s.cred, err = ts.GetCredentialRef(s.conn.CredentialRefID); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
		if s.conn.BackendVersionID != "" {
			if s.version, err = p.GetBackendVersion(s.conn.BackendVersionID); err != nil && !errors.Is(err, storage.ErrNotFound) {
				return nil, err
			}
		}
	}
	if s.set, err = storage.CurrentSet(ts); errors.Is(err, storage.ErrNotFound) {
		s.set = nil
	} else if err != nil {
		return nil, err
	}
	plat, err := storage.CurrentSet(p.PlatformPolicy())
	switch {
	case errors.Is(err, storage.ErrNotFound):
	case err != nil:
		return nil, err
	case plat != nil && plat.Version != nil:
		s.platformMissing = !slices.ContainsFunc(plat.Rules, func(r *storage.Rule) bool { return r.PackID == pk.ID })
	}
	cmds, err := p.ListCommands(storage.CommandFilter{PackID: pk.ID})
	if err != nil {
		return nil, err
	}
	for _, c := range cmds {
		s.cmds[c.Path] = c
	}
	settings, err := ts.ListCommandSettings(pk.ID)
	if err != nil {
		return nil, err
	}
	for _, st := range settings {
		// The every-environment row, which onboarding writes
		// (switchCommand), until the switch's API takes an environment.
		if st.EnvironmentID == "" {
			s.settings[st.CommandPath] = st.Enabled
		}
	}
	return s, nil
}

// grammar is the grammar of the connection's pinned version, else the
// pack's first.
func (s *situation) grammar(pk *pack.Pack) *pack.Grammar {
	if s.version != nil {
		if ref, _, err := pk.GrammarFor(s.version.Version); err == nil && ref.Grammar != nil {
			return ref.Grammar
		}
	}
	g, _ := pk.Grammar()
	return g
}

// onboardRule is the one tenant allow rule onboarding writes (D72): the
// pack, every command, the connection's environment, no constraints or
// limits; the tenant's enable switch on each read is the narrowing.
func onboardRule(pk *pack.Pack, tenantID, envID string) (*storage.Rule, error) {
	constraints, err := policy.ValidateConstraints(nil, pk, "*")
	if err != nil {
		return nil, err
	}
	limits, err := policy.ValidateLimits(nil)
	if err != nil {
		return nil, err
	}
	// One environment, the connection's (onboarding stays per
	// connection; EnvironmentList goes with bridges).
	return &storage.Rule{Effect: storage.EffectAllow, SubjectKind: storage.SubjectTenant, SubjectID: tenantID, PackID: pk.ID,
		CommandPattern: "*", EnvironmentIDs: storage.EnvironmentList(envID), ArgumentConstraints: constraints, Limits: limits}, nil
}

func pickEntry(pk *pack.Pack, tenantID, envID string, t targetPick) *storage.WhitelistEntry {
	// One environment, the connection's.
	// Onboarding sets up reads: its entries are read entries (D146).
	return &storage.WhitelistEntry{SubjectKind: storage.SubjectTenant, SubjectID: tenantID, PackID: pk.ID, TargetKind: t.Kind,
		Pattern: t.Pattern, EnvironmentIDs: storage.EnvironmentList(envID), ParentTarget: t.ParentTarget, Access: storage.AccessRead}
}

// hasRule reports whether the set holds the rule.
func (s *situation) hasRule(nr *storage.Rule) bool {
	if s.set == nil {
		return false
	}
	for _, r := range s.set.Rules {
		if sameRule(r, nr) {
			return true
		}
	}
	return false
}

// entries are the tenant's read whitelist patterns for a pack and kind that
// apply in an environment (those that list it and those for every
// environment). A write entry (D146) lets no read through, so onboarding,
// which sets up reads, never counts one.
func (s *situation) entries(pk *pack.Pack, tenantID, envID, kind string) []*storage.WhitelistEntry {
	var out []*storage.WhitelistEntry
	if s.set == nil {
		return out
	}
	for _, e := range s.set.Whitelist {
		// Membership in the entry's list (D143); a listed entry with no
		// ids applies nowhere.
		if e.PackID == pk.ID && e.TargetKind == kind && e.SubjectKind == storage.SubjectTenant && e.SubjectID == tenantID &&
			storage.AccessOf(e) == storage.AccessRead && policy.InEnvironments(e.EnvironmentIDs, envID) {
			out = append(out, e)
		}
	}
	return out
}

// firstExact is the first exact primary pattern of a kind, among the
// entries and then the picks, or "".
func (s *situation) firstExact(pk *pack.Pack, tenantID, envID, kind string, picks []targetPick) string {
	for _, e := range s.entries(pk, tenantID, envID, kind) {
		if e.ParentTarget == "" && policy.ValidTarget(e.Pattern) {
			return e.Pattern
		}
	}
	for _, t := range picks {
		if t.Kind == kind && t.ParentTarget == "" && policy.ValidTarget(t.Pattern) {
			return t.Pattern
		}
	}
	return ""
}

// suffixes are the suffix patterns (D150, "*@<domain>") of a kind, among
// the entries and then the picks, each once. With one and no exact entry,
// verify runs on the person's own target in that domain, which they give
// (tg connect asks for it), instead of on the first exact entry.
func (s *situation) suffixes(pk *pack.Pack, tenantID, envID, kind string, picks []targetPick) []string {
	var out []string
	add := func(p string) {
		if policy.IsSuffixPattern(kind, p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, e := range s.entries(pk, tenantID, envID, kind) {
		if e.ParentTarget == "" {
			add(e.Pattern)
		}
	}
	for _, t := range picks {
		if t.Kind == kind && t.ParentTarget == "" {
			add(t.Pattern)
		}
	}
	return out
}

// readStates says, for each read, what apply would do with it.
func (s *situation) readStates(o *onboarding, platformAdmin bool) []OnboardingReadView {
	out := []OnboardingReadView{}
	for _, path := range o.reads {
		v := OnboardingReadView{Path: path}
		cmd := s.cmds[path]
		switch {
		case cmd == nil || cmd.ReviewState == storage.ReviewRemoved:
			v.State = "unavailable"
		case cmd.Operation != "read" || cmd.ExposesCredentials:
			v.State = "unavailable"
		case cmd.ReviewState == storage.ReviewNew || cmd.ReviewState == storage.ReviewChanged:
			v.State = "needs_review"
			if platformAdmin {
				v.State = "will_review"
			}
		case s.settings[path]:
			v.State = "enabled"
		default:
			v.State = "will_enable"
		}
		if cmd != nil {
			v.FreeForm = cmd.FreeForm
		}
		out = append(out, v)
	}
	return out
}

// targetNeed is the target a read needs: its kind, and the value the core
// would give it (the connection's host, the explicit target, or the first
// exact whitelist pick), "" when there is none yet.
func (s *situation) targetNeed(o *onboarding, cmd *pack.Command, tenantID, explicit string) (kind, value string) {
	kind = cmd.RequiredTargetKind()
	switch {
	case kind == "":
		return "", ""
	case explicit != "" && kind == o.pk.Connection.Host.Target && s.conn != nil && strings.EqualFold(explicit, s.conn.UpstreamURL):
		// The connection's own host, as the connection holds it.
		return kind, s.conn.UpstreamURL
	case explicit != "":
		return kind, explicit
	case kind == o.pk.Connection.Host.Target && s.conn != nil:
		return kind, s.conn.UpstreamURL
	case kind == o.pk.Connection.Host.Target && o.host != "":
		return kind, o.host
	}
	envID := o.envID
	return kind, s.firstExact(o.pk, tenantID, envID, kind, o.picks)
}

// explicitHostTarget refuses an explicit target for a read whose target
// kind is the connection's host (twg's site, sqlcmd's server) unless it is
// that connection's host, case aside (422 invalid_target): the read would
// run on another host, so on another connection (host-target routing, or
// be denied by the connection host check), while verify writes its health
// and audit event to this one.
func explicitHostTarget(o *onboarding, s *situation, cmd *pack.Command, explicit string) error {
	kind := cmd.RequiredTargetKind()
	if explicit == "" || kind == "" || kind != o.pk.Connection.Host.Target || s.conn == nil || strings.EqualFold(explicit, s.conn.UpstreamURL) {
		return nil
	}
	return errf(http.StatusUnprocessableEntity, "invalid_target", "target %s is a %s, the connection's host kind, and connection %s is on %s; give host %s to read through the connection on that %s, or leave target out",
		printable(explicit), kind, s.conn.Name, s.conn.UpstreamURL, printable(explicit), kind)
}

// readArgs is the command line for an onboarding read: the pack's command
// word, the command's words, its fixed arguments, then the target through
// the command's first flag or argument source (pack-format.md section 12).
func readArgs(pk *pack.Pack, cmd *pack.Command, read pack.OnboardingRead, target string) []string {
	args := append([]string{pk.Command}, strings.Fields(read.Command)...)
	args = append(args, read.Args...)
	if target == "" {
		return args
	}
	for _, src := range cmd.Target.From {
		kind, name, _ := strings.Cut(src, ":")
		switch kind {
		case "flag":
			if f := cmd.FlagByName(name); f != nil {
				flag := f.Long
				if flag == "" {
					flag = f.Short
				}
				return append(args, flag, target)
			}
		case "argument":
			if cmd.ArgumentByName(name) != nil {
				return append(args, target)
			}
		}
	}
	return args
}

// help is the pack's credential help for the mode, with <host> filled.
func helpFor(o *onboarding, host string) *OnboardingHelp {
	h := o.ob.CredentialHelp.Local
	if o.mode == pack.ModeDocker {
		h = o.ob.CredentialHelp.Docker
	}
	if h == nil {
		return nil
	}
	out := &OnboardingHelp{Text: h.Text}
	switch {
	case h.Link == "":
	case strings.Contains(h.Link, pack.PlaceholderHost) && host == "":
		out.LinkNeedsHost = true
	default:
		link := strings.ReplaceAll(h.Link, pack.PlaceholderHost, host)
		out.Link = &link
	}
	return out
}

// suggestedExpiry is the expiryDays a pack's help link carries (twg's API
// token page), the plan's suggested default for the person's expiry (D72).
func suggestedExpiry(o *onboarding) *int {
	h := o.ob.CredentialHelp.Local
	if o.mode == pack.ModeDocker {
		h = o.ob.CredentialHelp.Docker
	}
	if h == nil || h.Link == "" {
		return nil
	}
	u, err := url.Parse(strings.ReplaceAll(h.Link, pack.PlaceholderHost, "host.example.test"))
	if err != nil {
		return nil
	}
	n, err := strconv.Atoi(u.Query().Get("expiryDays"))
	if err != nil || n < 1 || n > MaxExpiryDays {
		return nil
	}
	return &n
}

// variablesFor lists the variables the mode asks for, with their prompts.
func variablesFor(o *onboarding, docker bool) []OnboardingVariable {
	prompt := func(name, pattern string) string {
		for _, v := range o.ob.Variables {
			if (name != "" && v.Name == name) || (pattern != "" && v.Pattern == pattern) {
				return v.Prompt
			}
		}
		return ""
	}
	out := []OnboardingVariable{}
	add := func(name, pattern string, required bool, choice int) {
		v := OnboardingVariable{Prompt: prompt(name, pattern), Required: required}
		if name != "" {
			v.Name = &name
		} else {
			v.Pattern = &pattern
		}
		if choice >= 0 {
			c := choice
			v.Choice = &c
		}
		out = append(out, v)
	}
	pk := o.pk
	cr := pk.Connection.Credential
	switch {
	case docker && pk.ContainerRefusal() != "":
	case pk.HasCredentialVariables():
		for _, n := range cr.Variables {
			add(n, "", true, -1)
		}
		for _, n := range cr.OptionalVariables {
			add(n, "", false, -1)
		}
		for _, vp := range cr.VariablePatterns {
			add("", vp.Prefix+"<NAME>"+vp.Suffix, false, -1)
		}
		for i, s := range cr.OneOf {
			for _, n := range s.Variables {
				add(n, "", true, i)
			}
			for _, vp := range s.VariablePatterns {
				add("", vp.Prefix+"<NAME>"+vp.Suffix, true, i)
			}
		}
	case docker:
		for _, n := range pk.ContainerRequired() {
			add(n, "", true, -1)
		}
		if pk.ImportSecret() == "" {
			for _, n := range cr.Isolated.OptionalEnv {
				add(n, "", false, -1)
			}
		}
	}
	return out
}

// choicesFor lists the one_of sets with their labels.
func choicesFor(o *onboarding) []OnboardingChoice {
	out := []OnboardingChoice{}
	for i, s := range o.pk.Connection.Credential.OneOf {
		c := OnboardingChoice{Index: i, Variables: append([]string{}, s.Variables...)}
		if i < len(o.ob.Choices) {
			c.Label = o.ob.Choices[i]
		}
		for _, vp := range s.VariablePatterns {
			c.Variables = append(c.Variables, vp.Prefix+"<NAME>"+vp.Suffix)
		}
		out = append(out, c)
	}
	return out
}

// hostImportFor is the host import's executable data when the mode asks
// for its variable.
func hostImportFor(o *onboarding, vars []OnboardingVariable) *HostImportView {
	hi := o.ob.HostImport
	if hi == nil || o.pk.Executable == nil {
		return nil
	}
	asked := false
	for _, v := range vars {
		asked = asked || (v.Name != nil && *v.Name == hi.Variable)
	}
	if !asked {
		return nil
	}
	ex := o.pk.Executable
	view := &HostImportView{Variable: hi.Variable, Args: append([]string{}, hi.Args...), Value: hi.Value, Answers: map[string]string{},
		Executable: HostExecutable{Windows: ex.Windows, Linux: ex.Linux}, ClientOnly: true}
	for k, v := range hi.Answers {
		view.Answers[k] = v
	}
	if s := ex.Script.Windows; s != nil {
		view.Executable.Script.Windows = &HostScript{Interpreter: s.Interpreter, Path: s.Path}
	}
	if s := ex.Script.Linux; s != nil {
		view.Executable.Script.Linux = &HostScript{Interpreter: s.Interpreter, Path: s.Path}
	}
	if j := ex.Java; j != nil {
		view.Executable.Java = &HostJavaLaunch{WrapperDir: j.WrapperDir, ClassPath: j.ClassPath, MainClass: j.MainClass}
	}
	return view
}

func step(id, state, detail string) OnboardingStep {
	return OnboardingStep{ID: id, State: state, Detail: detail}
}

func failedStep(id string, err error) OnboardingStep {
	code, msg, _ := errCode(err, id)
	s := step(id, stateFailed, msg)
	s.ErrorCode = &code
	return s
}

func blockedStep(id, detail string) OnboardingStep {
	s := step(id, stateBlocked, detail)
	code := "needs_platform_admin"
	s.ErrorCode = &code
	return s
}

// credentialPlan says what the credential step would do, and the new
// reference's variables and provider when it would create one.
func (a *API) credentialPlan(o *onboarding, in *onboardingInput, s *situation) (OnboardingStep, []string, string, error) {
	n, err := credentialNeed(o.pk, a.docker, in.Choice)
	if err != nil {
		return OnboardingStep{}, nil, "", err
	}
	if s.conn != nil {
		return a.existingCredential(o, in, n, s.cred)
	}
	if n.none {
		if in.Provider != "" || in.File != nil || len(in.Variables) > 0 || in.Choice != nil {
			return OnboardingStep{}, nil, "", errf(http.StatusUnprocessableEntity, "invalid_field", "pack %s runs with the developer's own login in local mode; it takes no provider, file, variables or choice", o.pk.ID)
		}
		return step(stepCredential, stateNotNeeded, "the host provider: the backend uses your own login on this machine"), nil, storage.ProviderHost, nil
	}
	// Every credential variable optional (D126) and none named: no
	// reference is made; the connection gets the host reference, which
	// holds nothing, and the backend no secret. A provider or file with no
	// variable would make a reference that supplies nothing.
	if o.pk.RequiresNoCredential() && len(in.Variables) == 0 {
		if in.Provider != "" || in.File != nil {
			return OnboardingStep{}, nil, "", errf(http.StatusUnprocessableEntity, "invalid_variables", "pack %s's %s optional; name in variables the ones you give, or leave the provider out to go without",
				o.pk.ID, optionalWord(o.pk.Connection.Credential.OptionalVariables))
		}
		return step(stepCredential, stateNotNeeded, fmt.Sprintf("no credential: %s optional and not given", optionalWord(o.pk.Connection.Credential.OptionalVariables))), nil, storage.ProviderHost, nil
	}
	offered := a.offeredProviders()
	provider := in.Provider
	switch {
	case provider == "" && len(offered) > 0:
		provider = offered[0]
	case len(offered) == 0:
		// Only a pack whose variables are all optional (D126) gets here:
		// availability refuses any other.
		return OnboardingStep{}, nil, "", errf(http.StatusUnprocessableEntity, "provider_not_offered", "this core offers no provider to keep %s in; leave variables out to set the connection up without them", strings.Join(in.Variables, ", "))
	case provider != "" && !slices.Contains(offered, provider):
		return OnboardingStep{}, nil, "", errf(http.StatusUnprocessableEntity, "provider_not_offered", "provider must be one of %s here", strings.Join(offered, ", "))
	}
	if provider != storage.ProviderEnvFile && in.File != nil {
		return OnboardingStep{}, nil, "", errf(http.StatusUnprocessableEntity, "invalid_field", "file is for provider env_file only")
	}
	if n.sets > 1 && n.choice < 0 {
		return step(stepCredential, stateNeedsInput, "choose a credential set: "+strings.Join(o.ob.Choices, "; or ")), nil, provider, nil
	}
	if provider == storage.ProviderEnvFile && in.File == nil {
		return step(stepCredential, stateNeedsInput, "give file: the env file's absolute path, inside a folder credentials.env_file_dirs lists"), nil, provider, nil
	}
	if len(n.patterns) > 0 && len(in.Variables) == 0 {
		return step(stepCredential, stateNeedsInput, "give variables: the names for each instance of the chosen set"), nil, provider, nil
	}
	vars, err := referenceVariables(o.pk, a.docker, n, in.Variables)
	if err != nil {
		return OnboardingStep{}, nil, "", err
	}
	return step(stepCredential, stateCreate, fmt.Sprintf("a new %s reference supplying %s", provider, strings.Join(vars, ", "))), vars, provider, nil
}

// existingCredential checks the connection's reference against what was
// asked: a changed one_of choice, provider or variables after a reference
// exists is refused (choice_differs, D72: replacing it is not built).
func (a *API) existingCredential(o *onboarding, in *onboardingInput, n credNeed, cred *storage.CredentialRef) (OnboardingStep, []string, string, error) {
	if cred == nil {
		return OnboardingStep{}, nil, "", errf(http.StatusConflict, "credential_not_found", "the connection's credential reference is missing")
	}
	differs := func(what string) error {
		return errf(http.StatusConflict, "choice_differs", "the %s connection already has credential reference %s (%s, %s); %s, which onboarding does not change: set it up by hand, or disable the connection and onboard again",
			o.pk.ID, cred.ID, cred.Provider, strings.Join(cred.Variables, ", "), what)
	}
	if in.Provider != "" && in.Provider != cred.Provider {
		return OnboardingStep{}, nil, "", differs("provider " + in.Provider + " was asked")
	}
	if n.choice >= 0 && n.sets > 0 {
		if have := setOf(o.pk, cred.Variables); have >= 0 && have != n.choice {
			return OnboardingStep{}, nil, "", differs(fmt.Sprintf("it supplies set %d, and set %d was asked", have, n.choice))
		}
	}
	for _, v := range in.Variables {
		if !slices.Contains(cred.Variables, v) {
			return OnboardingStep{}, nil, "", differs("variable " + v + " was asked")
		}
	}
	if cred.Provider == storage.ProviderHost {
		if o.pk.RequiresNoCredential() && len(cred.Variables) == 0 {
			// D126: the connection was made without the optional variables.
			return step(stepCredential, stateNotNeeded, fmt.Sprintf("no credential: %s optional and was not given", optionalWord(o.pk.Connection.Credential.OptionalVariables))), nil, cred.Provider, nil
		}
		if !n.none {
			return OnboardingStep{}, nil, "", errf(http.StatusConflict, "credential_not_applicable", "the %s connection runs on the host provider, and in %s mode it needs a reference that supplies %s",
				o.pk.ID, o.mode, strings.Join(n.required, ", "))
		}
		return step(stepCredential, stateNotNeeded, "the host provider: the backend uses your own login on this machine"), nil, cred.Provider, nil
	}
	return step(stepCredential, stateExists, fmt.Sprintf("reference %s (%s) supplies %s", cred.ID, cred.Provider, strings.Join(cred.Variables, ", "))), cred.Variables, cred.Provider, nil
}

// hostDiffers refuses a host other than the existing connection's: moving
// a connection would silently carry its secret and its whitelist entries
// to another server, so onboarding never does it; a person does it
// deliberately with the connection route (as choice_differs refuses a
// changed credential set).
func hostDiffers(o *onboarding, conn *storage.Connection) error {
	if o.host == "" || strings.EqualFold(o.host, conn.UpstreamURL) {
		return nil
	}
	return errf(http.StatusUnprocessableEntity, "host_differs", "the %s connection %s is on host %s, not %s; onboarding never moves a connection (its secret and whitelist would go with it): move it deliberately with tg admin connection update %s --host %s --reason \"<why>\", or leave host out",
		o.pk.ID, conn.Name, conn.UpstreamURL, o.host, conn.Name, o.host)
}

// severalHosts says that the environment has several connections of a
// host-routed pack and the host that picks one is needed.
func severalHosts(o *onboarding, s *situation) string {
	where := "with no environment"
	if o.envName != "" {
		where = "in environment " + o.envName
	}
	return fmt.Sprintf("give host: the tenant has %d %s connections %s, one per %s, on %s; give the host of the one meant, or a new host for another connection",
		len(s.hosts), o.pk.ID, where, o.pk.Connection.Host.Target, strings.Join(s.hosts, ", "))
}

// nameNeeded says, for a new connection of a host-routed pack beside others
// in the environment, that the default name is one of theirs, so the new
// one needs a name of its own; "" when it does not.
func nameNeeded(o *onboarding, s *situation, in *onboardingInput) string {
	if s.conn != nil || in.Name != "" || o.host == "" {
		return ""
	}
	name := connectionName(o, in)
	for _, c := range s.envConns {
		if strings.EqualFold(c.Name, name) {
			return fmt.Sprintf("give name: connection %s (on %s) already has the default name %s; a second %s connection in the environment, on %s, needs a name of its own (tg connect --name)",
				c.Name, c.UpstreamURL, name, o.pk.ID, o.host)
		}
	}
	return ""
}

// hostRequired refuses a step that acts on the connection when the
// environment has several of a host-routed pack and no host says which
// (422 host_required), or nil.
func hostRequired(o *onboarding, s *situation) error {
	if s.conn != nil || len(s.hosts) == 0 {
		return nil
	}
	return errf(http.StatusUnprocessableEntity, "host_required", "%s", strings.TrimPrefix(severalHosts(o, s), "give host: "))
}

// connectionName is the new connection's name.
func connectionName(o *onboarding, in *onboardingInput) string {
	if in.Name != "" {
		return in.Name
	}
	if o.envName != "" {
		return o.pk.ID + "-" + o.envName
	}
	return o.pk.ID
}

// ---- plan ----

func (a *API) planOnboarding(req *request) (int, any, error) {
	var in onboardingInput
	if err := decode(req, &in); err != nil {
		return 0, nil, err
	}
	o, err := a.resolveOnboarding(req, &in)
	if err != nil {
		return 0, nil, err
	}
	var s *situation
	if err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		s, err = readSituation(tx, req.tenant.ID, o.pk, o.envID, o.host)
		return err
	}); err != nil {
		return 0, nil, err
	}
	n, err := credentialNeed(o.pk, a.docker, in.Choice)
	if err != nil {
		return 0, nil, err
	}
	host := o.host
	if host == "" && s.conn != nil {
		host = s.conn.UpstreamURL
	}
	plan := &OnboardingPlan{PackID: o.pk.ID, Mode: o.mode, EnvironmentID: nstr(o.envID), Environment: nstr(o.envName),
		HostExample: nstr(o.ob.HostExample), Help: helpFor(o, host), Providers: []OnboardingProvider{}, Choices: choicesFor(o), SuggestedExpiryDays: suggestedExpiry(o),
		Steps: []OnboardingStep{}, Reads: []OnboardingReadView{}, TargetKinds: []OnboardingTargetKind{}}
	plan.Variables = variablesFor(o, a.docker)
	plan.HostImport = hostImportFor(o, plan.Variables)
	if n.choice >= 0 {
		c := n.choice
		plan.Choice = &c
	}
	if s.conn != nil {
		plan.ConnectionID = &s.conn.ID
		if s.cred != nil && n.sets > 0 {
			if have := setOf(o.pk, s.cred.Variables); have >= 0 && plan.Choice == nil {
				plan.Choice = &have
			}
		}
	}
	ok, why, setup := a.availability(o.pk, n, s.conn != nil)
	plan.Available = ok
	plan.UnavailableReason, plan.Setup = nstr(why), nstr(setup)
	if !ok {
		return http.StatusOK, plan, nil
	}
	if !n.none && s.conn == nil {
		for i, p := range a.offeredProviders() {
			plan.Providers = append(plan.Providers, OnboardingProvider{Provider: p, Default: i == 0})
		}
	}
	tenantID := req.tenant.ID
	admin := req.person.IsPlatformAdmin

	// credential
	cs, _, _, err := a.credentialPlan(o, &in, s)
	if err != nil {
		code, msg, ok := errCode(err, stepCredential)
		if !ok {
			return 0, nil, err
		}
		cs = step(stepCredential, stateBlocked, msg)
		cs.ErrorCode = &code
	}
	plan.Steps = append(plan.Steps, cs)

	// connection
	switch {
	case s.conn != nil && hostDiffers(o, s.conn) != nil:
		_, msg, _ := errCode(hostDiffers(o, s.conn), stepConnection)
		hs := step(stepConnection, stateBlocked, msg)
		code := "host_differs"
		hs.ErrorCode = &code
		plan.Steps = append(plan.Steps, hs)
	case s.conn != nil:
		plan.Steps = append(plan.Steps, step(stepConnection, stateExists, fmt.Sprintf("connection %s on %s", s.conn.Name, s.conn.UpstreamURL)))
	case o.host == "" && len(s.hosts) > 0:
		plan.Steps = append(plan.Steps, step(stepConnection, stateNeedsInput, severalHosts(o, s)))
	case o.host == "":
		plan.Steps = append(plan.Steps, step(stepConnection, stateNeedsInput, "give host: the connection's upstream host"))
	case nameNeeded(o, s, &in) != "":
		plan.Steps = append(plan.Steps, step(stepConnection, stateNeedsInput, nameNeeded(o, s, &in)))
	default:
		plan.Steps = append(plan.Steps, step(stepConnection, stateCreate, fmt.Sprintf("connection %s on %s", connectionName(o, &in), o.host)))
	}

	// review and enable
	plan.Reads = s.readStates(o, admin)
	var toReview, waiting, toEnable []string
	for _, r := range plan.Reads {
		switch r.State {
		case "will_review":
			toReview, toEnable = append(toReview, r.Path), append(toEnable, r.Path)
		case "needs_review":
			waiting = append(waiting, r.Path)
		case "will_enable":
			toEnable = append(toEnable, r.Path)
		}
	}
	switch {
	case len(waiting) > 0:
		plan.Steps = append(plan.Steps, blockedStep(stepReview, "a platform administrator must review: "+strings.Join(waiting, ", ")))
	case len(toReview) > 0:
		plan.Steps = append(plan.Steps, step(stepReview, stateCreate, "review: "+strings.Join(toReview, ", ")))
	default:
		plan.Steps = append(plan.Steps, step(stepReview, stateExists, "every read is reviewed"))
	}
	switch {
	case len(toEnable) > 0:
		plan.Steps = append(plan.Steps, step(stepEnable, stateCreate, "enable: "+strings.Join(toEnable, ", ")))
	case len(waiting) > 0:
		plan.Steps = append(plan.Steps, blockedStep(stepEnable, "waiting for review: "+strings.Join(waiting, ", ")))
	default:
		plan.Steps = append(plan.Steps, step(stepEnable, stateExists, "every read is enabled"))
	}

	// rule and whitelist
	envID := o.envID
	if s.conn != nil {
		envID = s.conn.EnvironmentID
	}
	nr, err := onboardRule(o.pk, tenantID, envID)
	if err != nil {
		return 0, nil, err
	}
	if s.hasRule(nr) {
		plan.Steps = append(plan.Steps, step(stepRule, stateExists, "the tenant allows "+o.pk.ID+" in the environment"))
	} else {
		plan.Steps = append(plan.Steps, step(stepRule, stateCreate, `allow `+o.pk.ID+` "*" for the tenant in the environment`))
	}
	plan.Steps = append(plan.Steps, whitelistStep(o, s, tenantID, envID, false))

	// verify
	plan.Steps = append(plan.Steps, a.verifyPlanStep(o, s, tenantID))

	// A pack with environments is set up in one: without it, nothing that
	// is per environment can go ahead.
	if o.envRequired {
		_, msg, _ := errCode(environmentRequired(o), stepConnection)
		for i, st := range plan.Steps {
			switch st.ID {
			case stepConnection, stepRule, stepWhitelist:
				plan.Steps[i] = step(st.ID, stateNeedsInput, msg)
			}
		}
	}

	for _, k := range o.pk.Targets {
		tk := OnboardingTargetKind{Kind: k.Kind, Level: LevelPrimary, ParentKind: nstr(k.Parent), ConnectionHost: k.Kind == o.pk.Connection.Host.Target, WhitelistEntries: []string{}}
		if k.Parent != "" {
			tk.Level = LevelSecondary
		}
		for _, tf := range o.ob.TargetsFrom {
			tk.Listable = tk.Listable || tf.Kind == k.Kind
		}
		for _, e := range s.entries(o.pk, tenantID, envID, k.Kind) {
			tk.WhitelistEntries = append(tk.WhitelistEntries, scopeTargetText(e.Pattern, e.ParentTarget))
		}
		plan.TargetKinds = append(plan.TargetKinds, tk)
	}
	return http.StatusOK, plan, nil
}

// whitelistStep says what the whitelist step would do (done false) or did
// with the picks, before they are written.
func whitelistStep(o *onboarding, s *situation, tenantID, envID string, done bool) OnboardingStep {
	added, had := 0, 0
	for _, t := range o.picks {
		ne := pickEntry(o.pk, tenantID, envID, t)
		found := false
		if s.set != nil {
			for _, e := range s.set.Whitelist {
				found = found || sameEntry(e, ne)
			}
		}
		if found {
			had++
		} else {
			added++
		}
	}
	create, exists := stateCreate, stateExists
	if done {
		create = stateCreated
	}
	switch {
	case added > 0:
		return step(stepWhitelist, create, fmt.Sprintf("%d whitelist entries added, %d already there", added, had))
	case had > 0:
		return step(stepWhitelist, exists, fmt.Sprintf("all %d picks are already in the whitelist", had))
	}
	for _, k := range o.pk.Targets {
		if len(s.entries(o.pk, tenantID, envID, k.Kind)) > 0 {
			return step(stepWhitelist, exists, "no picks given; the whitelist already has entries for "+o.pk.ID)
		}
	}
	if kind := verifyKind(o, s); kind != "" && kind != o.pk.Connection.Host.Target {
		return step(stepWhitelist, stateNeedsInput, "pick at least one "+kind+": list them with onboarding targets, or type a pattern (none is preselected)")
	}
	return step(stepWhitelist, stateNotNeeded, "no picks given")
}

// verifyKind is the target kind the verify read needs, or "".
func verifyKind(o *onboarding, s *situation) string {
	g := s.grammar(o.pk)
	if g == nil || o.ob.Verify == nil {
		return ""
	}
	if cmd := g.FindCommand(o.ob.Verify.Command); cmd != nil {
		return cmd.RequiredTargetKind()
	}
	return ""
}

func (a *API) verifyPlanStep(o *onboarding, s *situation, tenantID string) OnboardingStep {
	g := s.grammar(o.pk)
	if g == nil || o.ob.Verify == nil {
		return step(stepVerify, stateBlocked, "the pack has no grammar or verify read loaded")
	}
	cmd := g.FindCommand(o.ob.Verify.Command)
	if cmd == nil {
		return step(stepVerify, stateBlocked, "the verify read is not in the connection's grammar")
	}
	kind, value := s.targetNeed(o, cmd, tenantID, "")
	if kind != "" && value == "" {
		if suf := s.suffixes(o.pk, tenantID, o.envID, kind, o.picks); len(suf) > 0 {
			return step(stepVerify, stateNeedsInput, "verify runs "+o.ob.Verify.Command+" on one "+kind+": give your own "+kind+", which must match "+strings.Join(suf, " or ")+" (tg connect asks for it)")
		}
		return step(stepVerify, stateNeedsInput, "verify runs "+o.ob.Verify.Command+" on one "+kind+": pick one exact "+kind)
	}
	what := o.ob.Verify.Command
	if value != "" {
		what += " on " + kind + " " + value
	}
	return step(stepVerify, stateCreate, "after apply and the secrets: run "+what)
}

// ---- apply ----

func (a *API) applyOnboarding(req *request) (int, any, error) {
	var b applyBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if b.Via != "cli" && b.Via != "ui" {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_via", "via names the client: cli or ui")
	}
	in := &b.onboardingInput
	o, err := a.resolveOnboarding(req, in)
	if err != nil {
		return 0, nil, err
	}
	if b.HostImportUsed && o.ob.HostImport == nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_field", "pack %s has no host import", o.pk.ID)
	}
	n, err := credentialNeed(o.pk, a.docker, in.Choice)
	if err != nil {
		return 0, nil, err
	}
	// What can be checked before anything is written is checked now, so a
	// wrong input writes nothing.
	var pre *situation
	if err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		pre, err = readSituation(tx, req.tenant.ID, o.pk, o.envID, o.host)
		return err
	}); err != nil {
		return 0, nil, err
	}
	if ok, why, setup := a.availability(o.pk, n, pre.conn != nil); !ok {
		if setup != "" {
			why += "; " + setup
		}
		return 0, nil, errf(http.StatusUnprocessableEntity, "onboarding_unavailable", "%s", why)
	}
	if o.envRequired {
		return 0, nil, environmentRequired(o)
	}
	cs, _, _, err := a.credentialPlan(o, in, pre)
	if err != nil {
		return 0, nil, err
	}
	if cs.State == stateNeedsInput {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "%s", cs.Detail)
	}
	if pre.conn != nil {
		if err := hostDiffers(o, pre.conn); err != nil {
			return 0, nil, err
		}
	}
	if pre.conn == nil && o.host == "" {
		if len(pre.hosts) > 0 {
			return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "%s", severalHosts(o, pre))
		}
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "host is required: the connection's upstream host")
	}
	if msg := nameNeeded(o, pre, in); msg != "" {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "%s", msg)
	}

	runID := ids.New()
	reason := strings.TrimSpace(b.Reason) + " (onboarding run " + runID + ")"
	res := &OnboardingResult{RunID: runID, PackID: o.pk.ID, EnvironmentID: nstr(o.envID), Steps: []OnboardingStep{}, SecretsNeeded: []string{}}
	tenantID := req.tenant.ID
	failed := false
	skip := func(ids ...string) {
		for _, id := range ids {
			res.Steps = append(res.Steps, step(id, stateSkipped, "an earlier step failed"))
		}
	}

	// 1. The credential reference and the connection, in one transaction.
	var conn *storage.Connection
	var cred *storage.CredentialRef
	var credStep, connStep OnboardingStep
	if pre.conn == nil {
		a.probeFor(o.pk.ID)
	}
	current := stepCredential
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(tenantID)
		s, err := readSituation(tx, tenantID, o.pk, o.envID, o.host)
		if err != nil {
			return err
		}
		current = stepCredential
		st, vars, provider, err := a.credentialPlan(o, in, s)
		if err != nil {
			return err
		}
		if s.conn != nil {
			conn, cred, credStep = s.conn, s.cred, st
			current = stepConnection
			if err := hostDiffers(o, conn); err != nil {
				return err
			}
			connStep = step(stepConnection, stateExists, fmt.Sprintf("connection %s on %s", conn.Name, conn.UpstreamURL))
			return nil
		}
		credID := ""
		if st.State == stateCreate {
			file := in.File
			c, err := a.newCredentialRef(&credentialBody{Provider: provider, File: file, Variables: vars})
			if err != nil {
				return err
			}
			if err := insertCredentialRef(ts, req, c, reason); err != nil {
				return err
			}
			cred, credID = c, c.ID
			credStep = step(stepCredential, stateCreated, fmt.Sprintf("reference %s (%s) supplying %s", c.ID, c.Provider, strings.Join(c.Variables, ", ")))
		} else {
			credStep = step(stepCredential, st.State, st.Detail)
		}
		current = stepConnection
		name := connectionName(o, in)
		packID := o.pk.ID
		cb := &connectionBody{PackID: &packID, Name: &name, UpstreamURL: &o.host}
		if o.envID != "" {
			cb.EnvironmentID = &o.envID
		}
		if credID != "" {
			cb.CredentialRefID = &credID
		}
		conn = newConnectionRow(packID, req.now)
		if err := a.insertConnection(tx, req, conn, cb, reason); err != nil {
			return err
		}
		if cred == nil {
			if cred, err = ts.GetCredentialRef(conn.CredentialRefID); err != nil {
				return err
			}
		}
		connStep = step(stepConnection, stateCreated, fmt.Sprintf("connection %s on %s", conn.Name, conn.UpstreamURL))
		return nil
	})
	if err != nil {
		if _, _, ok := errCode(err, current); !ok {
			return 0, nil, err
		}
		failed = true
		switch {
		case current == stepCredential:
			res.Steps = append(res.Steps, failedStep(stepCredential, err))
			skip(stepConnection)
		case credStep.State == stateCreated:
			// The new reference was rolled back with the connection.
			res.Steps = append(res.Steps, step(stepCredential, stateSkipped, "not written: the connection step failed in the same transaction"), failedStep(stepConnection, err))
		default:
			// Nothing was to be written for it (an existing reference, or the
			// host provider): its state stands.
			res.Steps = append(res.Steps, credStep, failedStep(stepConnection, err))
		}
		skip(stepReview, stepEnable, stepRule, stepWhitelist)
		conn, cred = nil, nil
	} else {
		res.Steps = append(res.Steps, credStep, connStep)
		res.ConnectionID, res.CredentialRefID = &conn.ID, &cred.ID
	}

	// 2. Review, by a platform administrator only (D72).
	var blocked []string
	if !failed {
		var reviewed []string
		err = a.db.Write(req.ctx, func(tx storage.Tx) error {
			p := tx.Platform()
			reviewed, blocked = nil, nil
			for _, path := range o.reads {
				cmd, err := p.FindCommand(o.pk.ID, path)
				if errors.Is(err, storage.ErrNotFound) {
					return errf(http.StatusConflict, "command_not_found", "no command %q in pack %q's catalog", path, o.pk.ID)
				}
				if err != nil {
					return err
				}
				switch cmd.ReviewState {
				case storage.ReviewReviewed:
				case storage.ReviewRemoved:
					return errf(http.StatusConflict, "command_removed", "%s %s is no longer in any grammar", o.pk.ID, path)
				default:
					if !req.person.IsPlatformAdmin {
						blocked = append(blocked, path)
						continue
					}
					if err := reviewCommand(tx, req, cmd, reason); err != nil {
						return err
					}
					reviewed = append(reviewed, path)
				}
			}
			return nil
		})
		switch {
		case err != nil:
			if _, _, ok := errCode(err, stepReview); !ok {
				return 0, nil, err
			}
			failed = true
			res.Steps = append(res.Steps, failedStep(stepReview, err))
			skip(stepEnable, stepRule, stepWhitelist)
		case len(blocked) > 0:
			detail := "a platform administrator must review: " + strings.Join(blocked, ", ")
			if len(reviewed) > 0 {
				detail = "reviewed: " + strings.Join(reviewed, ", ") + "; " + detail
			}
			res.Steps = append(res.Steps, blockedStep(stepReview, detail))
		case len(reviewed) > 0:
			res.Steps = append(res.Steps, step(stepReview, stateCreated, "reviewed: "+strings.Join(reviewed, ", ")))
		default:
			res.Steps = append(res.Steps, step(stepReview, stateExists, "every read is reviewed"))
		}
	}

	// 3. Enable the reviewed reads (D73: free-form reads included; a read
	// that is not a read, prints a credential, or is new or changed is
	// refused as the admin route refuses it).
	if !failed {
		var enabled []string
		err = a.db.Write(req.ctx, func(tx storage.Tx) error {
			enabled = nil
			for _, path := range o.reads {
				if slices.Contains(blocked, path) {
					continue
				}
				// No writes set: onboarding enables reads only (D96, D146).
				_, changed, err := switchCommand(tx, req, o.pk.ID, path, true, reason, nil)
				if err != nil {
					return err
				}
				if changed {
					enabled = append(enabled, path)
				}
			}
			return nil
		})
		switch {
		case err != nil:
			if _, _, ok := errCode(err, stepEnable); !ok {
				return 0, nil, err
			}
			failed = true
			res.Steps = append(res.Steps, failedStep(stepEnable, err))
			skip(stepRule, stepWhitelist)
		case len(blocked) > 0:
			detail := "waiting for review: " + strings.Join(blocked, ", ")
			if len(enabled) > 0 {
				detail = "enabled: " + strings.Join(enabled, ", ") + "; " + detail
			}
			res.Steps = append(res.Steps, blockedStep(stepEnable, detail))
		case len(enabled) > 0:
			res.Steps = append(res.Steps, step(stepEnable, stateCreated, "enabled: "+strings.Join(enabled, ", ")))
		default:
			res.Steps = append(res.Steps, step(stepEnable, stateExists, "every read is enabled"))
		}
	}

	// 4. The allow rule and the whitelist picks: one policy version.
	if !failed {
		envID := conn.EnvironmentID
		if envID == "" && policy.HasEnvironments(o.pk) {
			return 0, nil, fmt.Errorf("onboarding reached the policy step for %s with no environment", o.pk.ID)
		}
		nr, err := onboardRule(o.pk, tenantID, envID)
		if err != nil {
			return 0, nil, err
		}
		var ruleStep, wlStep OnboardingStep
		var number *int
		err = a.db.Write(req.ctx, func(tx storage.Tx) error {
			s, err := readSituation(tx, tenantID, o.pk, o.envID, conn.UpstreamURL)
			if err != nil {
				return err
			}
			wlStep = whitelistStep(o, s, tenantID, envID, true)
			ruleNew := !s.hasRule(nr)
			if ruleNew {
				ruleStep = step(stepRule, stateCreated, `allow `+o.pk.ID+` "*" for the tenant in the environment`)
			} else {
				ruleStep = step(stepRule, stateExists, "the tenant allows "+o.pk.ID+" in the environment")
			}
			change := fmt.Sprintf("onboarding run %s: %s", runID, o.pk.ID)
			d, err := writePolicyVersion(tx, req, reason, change, func(_ storage.Tx, rules []*storage.Rule, wl []*storage.WhitelistEntry) ([]*storage.Rule, []*storage.WhitelistEntry, error) {
				added := false
				if ruleNew {
					for _, r := range rules {
						if r.Effect == storage.EffectAllow && r.PackID == nr.PackID {
							if name := policy.ConflictingFills(o.pk, r.CommandPattern, r.ArgumentConstraints, nr.CommandPattern, nr.ArgumentConstraints); name != "" {
								return nil, nil, errf(http.StatusUnprocessableEntity, "invalid_argument_constraints",
									"rule %s of this policy fills %s with another value when it is absent, for a command both rules cover", r.ID, name)
							}
						}
					}
					rules, added = append(rules, nr), true
				}
				for _, t := range o.picks {
					ne := pickEntry(o.pk, tenantID, envID, t)
					dup := false
					for _, e := range wl {
						dup = dup || sameEntry(e, ne)
					}
					if !dup {
						wl, added = append(wl, ne), true
					}
				}
				if !added {
					return nil, nil, errNoChange
				}
				return rules, wl, nil
			})
			if errors.Is(err, errNoChange) {
				return nil
			}
			if err != nil {
				return err
			}
			if d.Version != nil {
				v := d.Version.Number
				number = &v
			}
			return nil
		})
		if err != nil {
			if _, _, ok := errCode(err, stepRule); !ok {
				return 0, nil, err
			}
			failed = true
			res.Steps = append(res.Steps, failedStep(stepRule, err), step(stepWhitelist, stateSkipped, "not written: the rule failed in the same policy version"))
		} else {
			res.Steps = append(res.Steps, ruleStep, wlStep)
			res.PolicyVersionNumber = number
		}
	}

	// What is left to do.
	res.Outcome = "complete"
	for _, st := range res.Steps {
		switch st.State {
		case stateFailed:
			res.Outcome = stateFailed
		case stateBlocked, stateNeedsInput:
			if res.Outcome != stateFailed {
				res.Outcome = "incomplete"
			}
		}
	}
	// next is for the person reading it (tg connect, the admin UI): plain
	// words, no API path (an API client reads secrets_needed and the
	// contract).
	var next []string
	if cred != nil && (cred.Provider == storage.ProviderOSStore || cred.Provider == storage.ProviderVolumeStore) && cred.RotatedAt == nil {
		res.SecretsNeeded = append(res.SecretsNeeded, cred.Variables...)
		next = append(next, "set the "+secretsWord(cred.Variables))
	}
	for _, st := range res.Steps {
		var say string
		switch {
		case st.State == stateBlocked:
			say = "ask a platform administrator to approve the new reads, then set it up again"
		case st.ID == stepWhitelist && st.State == stateNeedsInput:
			say = "pick the targets the tenant may use, then set it up again"
		}
		if say != "" && !slices.Contains(next, say) {
			next = append(next, say)
		}
	}
	switch {
	case failed:
		next = append(next, "fix what the failed step says and set it up again: what is done is kept")
	default:
		next = append(next, "check that the connection works")
	}
	res.Next = sentence(strings.Join(next, "; then "))

	// The run's own event: what was asked and what each step did. The
	// reused steps wrote their own events above.
	var states []map[string]any
	for _, st := range res.Steps {
		m := map[string]any{"id": st.ID, "state": st.State}
		if st.ErrorCode != nil {
			m["error_code"] = *st.ErrorCode
		}
		states = append(states, m)
	}
	after := map[string]any{"run_id": runID, "pack_id": o.pk.ID, "environment_id": nstr(o.envID), "via": b.Via,
		"host_import_used": map[string]any{"value": b.HostImportUsed, "client_asserted": true},
		"picks":            o.picks, "reads": o.reads, "steps": states, "outcome": res.Outcome, "connection_id": res.ConnectionID, "credential_ref_id": res.CredentialRefID}
	if err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		return tx.Tenant(tenantID).AppendAudit(audit(req, storage.ActionOnboardingApply, "onboarding_run", runID, nil, after, b.Reason))
	}); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, res, nil
}

// ---- rotate ----

type rotateBody struct {
	PackID      string `json:"pack_id"`
	Environment string `json:"environment"`
	// Host picks the connection when the environment has several of a
	// host-routed pack (host-target routing).
	Host   string `json:"host"`
	Reason string `json:"reason"`
}

// rotateOnboarding names the reference whose secrets are to be replaced
// and the variables to set; the client then sets each through PUT
// .../credentials/{id}/secrets/{variable}, with an optional expires_at.
func (a *API) rotateOnboarding(req *request) (int, any, error) {
	var b rotateBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	o, err := a.resolveOnboarding(req, &onboardingInput{PackID: b.PackID, Environment: b.Environment, Host: b.Host})
	if err != nil {
		return 0, nil, err
	}
	var out *OnboardingRotation
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		s, err := readSituation(tx, req.tenant.ID, o.pk, o.envID, o.host)
		if err != nil {
			return err
		}
		if err := hostRequired(o, s); err != nil {
			return err
		}
		if s.conn == nil {
			return errf(http.StatusNotFound, "connection_not_found", "the tenant has no active %s connection in that environment; onboard it first", o.pk.ID)
		}
		c := s.cred
		switch {
		case c == nil:
			return errf(http.StatusConflict, "credential_not_found", "the connection's credential reference is missing")
		case c.RemovedAt != nil:
			return errf(http.StatusConflict, "credential_removed", "the connection's credential reference was removed")
		case c.Provider == storage.ProviderHost && o.pk.RequiresNoCredential():
			return errf(http.StatusConflict, "nothing_to_rotate", "the %s connection was set up without a secret (%s optional); to give one, add a reference with tg admin credential add and name it with tg admin connection update %s --credential <id>",
				o.pk.ID, optionalWord(o.pk.Connection.Credential.OptionalVariables), s.conn.Name)
		case c.Provider == storage.ProviderHost:
			return errf(http.StatusConflict, "nothing_to_rotate", "the %s connection runs on your own login on this machine (the host provider); sign in again with the backend's own CLI", o.pk.ID)
		case c.Provider == storage.ProviderEnvFile:
			return errf(http.StatusConflict, "env_file_reference", "the %s connection reads its secrets from the env file %s; replace them in that file", o.pk.ID, c.Locator)
		}
		if _, err := a.storeFor(c.Provider); err != nil {
			return err
		}
		out = &OnboardingRotation{PackID: o.pk.ID, EnvironmentID: nstr(s.conn.EnvironmentID), ConnectionID: s.conn.ID, CredentialRefID: c.ID,
			Provider: c.Provider, Variables: append([]string{}, c.Variables...), RotatedAt: c.RotatedAt, ExpiresAt: c.ExpiresAt,
			SuggestedExpiryDays: suggestedExpiry(o),
			Next:                sentence("set the new " + secretsWord(c.Variables) + ", with its expiry date if it has one; then check that the connection works")}
		after := map[string]any{"pack_id": o.pk.ID, "environment_id": nstr(s.conn.EnvironmentID), "connection_id": s.conn.ID, "variables": c.Variables}
		return tx.Tenant(req.tenant.ID).AppendAudit(audit(req, storage.ActionOnboardingRotate, "credential_ref", c.ID, nil, after, b.Reason))
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// ---- verify and targets ----

type verifyBody struct {
	PackID      string `json:"pack_id"`
	Environment string `json:"environment"`
	// Target is an exact target for the verify read, instead of the first
	// whitelist pick; it is checked like any request's.
	Target string `json:"target"`
	// Host picks the connection when the environment has several of a
	// host-routed pack (host-target routing).
	Host   string `json:"host"`
	Reason string `json:"reason"`
}

type targetsBody struct {
	PackID      string `json:"pack_id"`
	Environment string `json:"environment"`
	Host        string `json:"host"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
}

// readSetup finds the connection and the grammar a read runs on: for a
// host-routed pack with several connections in the environment, the one on
// host.
func (a *API) readSetup(req *request, packID, env, host, target string) (*onboarding, *situation, error) {
	if target != "" && !policy.ValidTarget(target) {
		return nil, nil, errf(http.StatusUnprocessableEntity, "invalid_target", "target %q is not a valid target value", printable(target))
	}
	o, err := a.resolveOnboarding(req, &onboardingInput{PackID: packID, Environment: env, Host: host})
	if err != nil {
		return nil, nil, err
	}
	var s *situation
	if err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		s, err = readSituation(tx, req.tenant.ID, o.pk, o.envID, o.host)
		return err
	}); err != nil {
		return nil, nil, err
	}
	if err := hostRequired(o, s); err != nil {
		return nil, nil, err
	}
	if s.conn == nil {
		return nil, nil, errf(http.StatusNotFound, "connection_not_found", "the tenant has no active %s connection in that environment; apply first", o.pk.ID)
	}
	if a.runRead == nil {
		return nil, nil, errf(http.StatusNotImplemented, "not_available", "running onboarding reads is not available")
	}
	return o, s, nil
}

// onboardCommand is a read the block names, found in the connection's
// grammar, refused unless it is a read that never prints a credential
// (B5): the loader checks the same, and decide denies it again.
func onboardCommand(o *onboarding, s *situation, path string) (*pack.Command, error) {
	g := s.grammar(o.pk)
	var cmd *pack.Command
	if g != nil {
		cmd = g.FindCommand(path)
	}
	switch {
	case cmd == nil:
		return nil, errf(http.StatusConflict, "command_not_found", "%s %s is not in the grammar of the connection's backend version", o.pk.ID, path)
	case cmd.Operation != "read" || cmd.ExposesCredentials || cmd.NeedsLocalFiles:
		return nil, errf(http.StatusConflict, "operation_not_available", "%s %s is not a read onboarding may run", o.pk.ID, path)
	}
	return cmd, nil
}

func (a *API) verifyOnboarding(req *request) (int, any, error) {
	var b verifyBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	reason, err := optionalReason(b.Reason)
	if err != nil {
		return 0, nil, err
	}
	if reason == "" {
		reason = "verified with onboarding"
	}
	o, s, err := a.readSetup(req, b.PackID, b.Environment, b.Host, b.Target)
	if err != nil {
		return 0, nil, err
	}
	cmd, err := onboardCommand(o, s, o.ob.Verify.Command)
	if err != nil {
		return 0, nil, err
	}
	if err := explicitHostTarget(o, s, cmd, b.Target); err != nil {
		return 0, nil, err
	}
	out := &OnboardingVerifyResult{PackID: o.pk.ID, EnvironmentID: nstr(s.conn.EnvironmentID), ConnectionID: s.conn.ID,
		Health: s.conn.LastHealthStatus, Messages: []string{}}
	kind, target := s.targetNeed(o, cmd, req.tenant.ID, b.Target)
	if kind != "" && target == "" {
		out.Outcome, out.NeedsKind = "needs_targets", &kind
		out.Messages = append(out.Messages, fmt.Sprintf("verify runs %s on one %s: pick an exact %s for the whitelist, or give target", o.ob.Verify.Command, kind, kind))
		return http.StatusOK, out, nil
	}
	out.Target = nstr(target)
	res, err := a.runRead(req.r, req.tenant.ID, &OnboardRead{Args: readArgs(o.pk, cmd, *o.ob.Verify, target), Environment: s.conn.EnvironmentID})
	if err != nil {
		return 0, nil, err
	}
	fillRun(res, &out.ExecutionID, &out.Decision, &out.DecisionSource, &out.ExitCode, &out.GatewayMS, &out.BackendMS)
	out.Messages = append(out.Messages, res.Messages...)
	out.Outcome = runOutcome(res, "healthy", "failing")
	health := ""
	switch out.Outcome {
	case "healthy":
		health = storage.HealthHealthy
	case "failing":
		health = storage.HealthFailing
	}
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		if health != "" {
			c, err := ts.GetConnection(s.conn.ID)
			if err != nil {
				return err
			}
			now := req.now
			c.LastHealthStatus, c.LastHealthAt = health, &now
			if err := ts.UpdateConnection(c); err != nil {
				return err
			}
			out.Health = health
		}
		after := map[string]any{"pack_id": o.pk.ID, "environment_id": nstr(s.conn.EnvironmentID), "outcome": out.Outcome, "decision": res.Decision,
			"decision_source": res.DecisionSource, "exit_code": res.ExitCode, "health": out.Health, "execution_id": nstr(res.ExecutionID)}
		return ts.AppendAudit(audit(req, storage.ActionOnboardingVerify, "connection", s.conn.ID, nil, after, reason))
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// fillRun copies a run's decision and timings into a result.
func fillRun(res *OnboardReadResult, id, decision, source **string, exit **int, gw, be **float64) {
	*id, *decision, *source = nstr(res.ExecutionID), nstr(res.Decision), nstr(res.DecisionSource)
	e, g, b := res.ExitCode, res.GatewayMS, res.BackendMS
	*exit, *gw, *be = &e, &g, &b
}

// runOutcome classifies a run: ok when the backend ran and exited 0, bad
// when it ran and failed, limited at a limit, else configuration_gap: the
// policy, the whitelist, a command setting or the gateway's own
// preconditions refused it, so the backend was never asked.
func runOutcome(res *OnboardReadResult, ok, bad string) string {
	switch {
	case res.Decision == "limited":
		return "limited"
	case res.Decision != "allow" || !res.Ran:
		return "configuration_gap"
	case res.ExitCode == 0:
		return ok
	}
	return bad
}

func (a *API) targetsOnboarding(req *request) (int, any, error) {
	var b targetsBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	o, s, err := a.readSetup(req, b.PackID, b.Environment, b.Host, b.Target)
	if err != nil {
		return 0, nil, err
	}
	var tf *pack.TargetsFrom
	for i := range o.ob.TargetsFrom {
		if o.ob.TargetsFrom[i].Kind == b.Kind {
			tf = &o.ob.TargetsFrom[i]
		}
	}
	if tf == nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "not_listable", "no read of pack %s lists %q; type a pattern instead", o.pk.ID, printable(b.Kind))
	}
	cmd, err := onboardCommand(o, s, tf.Command)
	if err != nil {
		return 0, nil, err
	}
	if err := explicitHostTarget(o, s, cmd, b.Target); err != nil {
		return 0, nil, err
	}
	out := &OnboardingTargets{PackID: o.pk.ID, EnvironmentID: nstr(s.conn.EnvironmentID), ConnectionID: s.conn.ID, Kind: b.Kind,
		Choices: []TargetChoice{}, Messages: []string{}}
	kind, target := s.targetNeed(o, cmd, req.tenant.ID, b.Target)
	if kind != "" && target == "" {
		out.Outcome, out.NeedsKind = "needs_targets", &kind
		out.Messages = append(out.Messages, fmt.Sprintf("%s lists %s inside one %s: pick an exact %s first, or give target", tf.Command, b.Kind, kind, kind))
		return http.StatusOK, out, nil
	}
	if o.pk.ParentKind(b.Kind) != "" {
		out.ParentTarget = nstr(target)
	}
	res, err := a.runRead(req.r, req.tenant.ID, &OnboardRead{Args: readArgs(o.pk, cmd, tf.OnboardingRead, target), Environment: s.conn.EnvironmentID, Output: true})
	if err != nil {
		return 0, nil, err
	}
	stdout := res.Stdout
	res.Stdout = nil
	fillRun(res, &out.ExecutionID, &out.Decision, &out.DecisionSource, &out.ExitCode, &out.GatewayMS, &out.BackendMS)
	out.Messages = append(out.Messages, res.Messages...)
	out.Outcome = runOutcome(res, "listed", "failed")
	if out.Outcome != "listed" {
		return http.StatusOK, out, nil
	}
	choices, truncated, skipped, why := extractChoices(stdout, tf)
	if why != "" {
		out.Outcome = "failed"
		out.Messages = append(out.Messages, why)
		return http.StatusOK, out, nil
	}
	out.Choices, out.Truncated, out.Skipped = choices, truncated, skipped
	return http.StatusOK, out, nil
}

// extractChoices reads the value and label pairs out of a listing's JSON
// answer, at the pack's paths: values that are strings or numbers, one line
// of at most MaxChoiceRunes characters (a longer or multi-line value is
// skipped, never cut: a cut value would whitelist something else), each
// once; labels cut to MaxChoiceRunes with control characters dropped; at
// most MaxChoices (truncated past that). Nothing else of the answer is
// kept. why says, without quoting the answer, why it could not be read.
func extractChoices(stdout []byte, tf *pack.TargetsFrom) (choices []TargetChoice, truncated bool, skipped int, why string) {
	choices = []TargetChoice{}
	dec := json.NewDecoder(bytes.NewReader(stdout))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return choices, false, 0, "the answer of " + tf.Command + " is not JSON"
	}
	items, ok := jsonAt(root, tf.Items).([]any)
	if !ok {
		return choices, false, 0, "the answer of " + tf.Command + " holds no list at " + tf.Items
	}
	seen := map[string]bool{}
	for _, it := range items {
		v, ok := scalar(jsonAt(it, tf.Value))
		if !ok || v == "" || utf8.RuneCountInString(v) > MaxChoiceRunes || hasControl(v) || seen[v] {
			skipped++
			continue
		}
		if len(choices) == MaxChoices {
			truncated = true
			break
		}
		label := v
		if tf.Label != "" {
			if l, ok := scalar(jsonAt(it, tf.Label)); ok && l != "" {
				label = l
			}
		}
		label = strings.Map(func(r rune) rune {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
				return -1
			}
			return r
		}, label)
		if utf8.RuneCountInString(label) > MaxChoiceRunes {
			label = string([]rune(label)[:MaxChoiceRunes])
		}
		seen[v] = true
		choices = append(choices, TargetChoice{Value: v, Label: label})
	}
	return choices, truncated, skipped, ""
}

// jsonAt follows a JSON path ("$", or keys separated by dots).
func jsonAt(v any, path string) any {
	if path == "$" {
		return v
	}
	for _, key := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[key]
	}
	return v
}

func scalar(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case json.Number:
		return x.String(), true
	}
	return "", false
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || (r >= 0x7f && r <= 0x9f) })
}

// ---- status ----

func (a *API) onboardingStatus(req *request) (int, any, error) {
	q := req.r.URL.Query()
	packFilter, envFilter := q.Get("pack_id"), q.Get("environment")
	var ids []string
	for id, pk := range a.packs {
		// Filtered by environment alone, a pack without environments has
		// nothing in it and is left out; named, it is refused below.
		if pk.Onboarding != nil && (packFilter == "" || packFilter == id) &&
			(envFilter == "" || packFilter != "" || policy.HasEnvironments(pk)) {
			ids = append(ids, id)
		}
	}
	if packFilter != "" && len(ids) == 0 {
		return 0, nil, errf(http.StatusUnprocessableEntity, "no_onboarding", "no loaded pack %q has an onboarding block", printable(packFilter))
	}
	sort.Strings(ids)
	list := OnboardingStatusList{Items: []OnboardingStatus{}}
	for _, id := range ids {
		o := &onboarding{pk: a.packs[id], ob: a.packs[id].Onboarding, mode: a.mode(), reads: a.packs[id].Onboarding.DefaultReads}
		var envIDs []string
		names := map[string]string{}
		// hosts are the hosts of each environment's active connections of
		// a host-routed pack, which may have several (one line each).
		hosts := map[string][]string{}
		err := a.db.Read(req.ctx, func(tx storage.Tx) error {
			ts := tx.Tenant(req.tenant.ID)
			envs, err := ts.AllEnvironments()
			if err != nil {
				return err
			}
			for _, e := range envs {
				names[e.ID] = e.Label
			}
			conns, err := ts.ListConnections(storage.Page{})
			if err != nil {
				return err
			}
			for _, c := range conns {
				if c.PackID == id && c.Status == storage.StatusActive {
					if !slices.Contains(envIDs, c.EnvironmentID) {
						envIDs = append(envIDs, c.EnvironmentID)
					}
					hosts[c.EnvironmentID] = append(hosts[c.EnvironmentID], c.UpstreamURL)
				}
			}
			return nil
		})
		if err != nil {
			return 0, nil, err
		}
		if envFilter != "" {
			envID, _, err := a.onboardingEnvironment(req, o.pk, envFilter)
			if err != nil {
				return 0, nil, err
			}
			envIDs = []string{envID}
		} else if len(envIDs) == 0 {
			envIDs = []string{""}
		}
		sort.Strings(envIDs)
		for _, envID := range envIDs {
			o.envID, o.envName = envID, names[envID]
			// One line per connection: a host-routed pack's environment
			// with several has a line for each host, in host order.
			envHosts := []string{""}
			if o.pk.HostRouted() && len(hosts[envID]) > 1 {
				envHosts = slices.Clone(hosts[envID])
				sort.Slice(envHosts, func(i, j int) bool { return strings.ToLower(envHosts[i]) < strings.ToLower(envHosts[j]) })
			}
			for _, h := range envHosts {
				var s *situation
				if err := a.db.Read(req.ctx, func(tx storage.Tx) error {
					s, err = readSituation(tx, req.tenant.ID, o.pk, envID, h)
					return err
				}); err != nil {
					return 0, nil, err
				}
				o.host = h
				list.Items = append(list.Items, statusOf(o, s, req.tenant.ID, req.now))
			}
			o.host = ""
		}
	}
	return http.StatusOK, list, nil
}

// statusOf works out one connection's onboarding state, in the order a
// person would meet the gaps.
func statusOf(o *onboarding, s *situation, tenantID string, now time.Time) OnboardingStatus {
	st := OnboardingStatus{PackID: o.pk.ID, EnvironmentID: nstr(o.envID), Environment: nstr(o.envName), ExpiryState: "none"}
	// The next step in plain words for the person reading it (tg connect
	// --status, the admin UI), naming both front ends; never an API path.
	connect := "tg connect " + o.pk.ID
	switch {
	case o.envName != "":
		connect += " --env " + o.envName
	case policy.HasEnvironments(o.pk):
		connect += " --env <environment>"
	}
	if o.host != "" {
		// One of several connections in the environment (host-target
		// routing): the command names its host.
		connect += " --host " + o.host
	}
	both := " (" + connect + ", or Add connection in the admin UI)"
	if s.conn == nil {
		st.State, st.NextStep = "not_started", "Not set up yet: set it up with "+connect+" or Add connection in the admin UI"
		return withPlatformHint(st, s, o.pk.ID)
	}
	c := s.conn
	st.ConnectionID, st.LastHealthStatus, st.LastVerifyAt = &c.ID, &c.LastHealthStatus, c.LastHealthAt
	st.Host = &c.UpstreamURL
	store := false
	if cr := s.cred; cr != nil {
		st.CredentialRefID, st.Provider = &cr.ID, &cr.Provider
		st.RotatedAt, st.ExpiresAt = cr.RotatedAt, cr.ExpiresAt
		store = cr.Provider == storage.ProviderOSStore || cr.Provider == storage.ProviderVolumeStore
		switch {
		case cr.ExpiresAt != nil && !now.Before(*cr.ExpiresAt):
			st.ExpiryState = "expired"
		case cr.ExpiresAt != nil && cr.ExpiresAt.Sub(now) <= ExpiringDays*24*time.Hour:
			st.ExpiryState = "expiring"
		case cr.ExpiresAt != nil:
			st.ExpiryState = "ok"
		}
		if cr.RotatedAt != nil {
			days := int(now.Sub(*cr.RotatedAt).Hours() / 24)
			st.SecretAgeDays = &days
		}
	}
	verified := c.LastHealthAt != nil && c.LastHealthStatus != storage.HealthNotChecked &&
		(st.RotatedAt == nil || c.LastHealthAt.After(*st.RotatedAt))
	var waiting bool
	enabled := true
	for _, r := range s.readStates(o, false) {
		waiting = waiting || r.State == "needs_review"
	}
	if o.ob.Verify != nil {
		enabled = s.settings[o.ob.Verify.Command]
	}
	nr, err := onboardRule(o.pk, tenantID, c.EnvironmentID)
	kind := verifyKind(o, s)
	switch {
	case store && st.RotatedAt == nil:
		what := "the secret"
		if s.cred != nil {
			what = "the " + secretsWord(s.cred.Variables)
		}
		st.State, st.NextStep = "secret_missing", "Set "+what+both
	case waiting:
		st.State, st.NextStep = "needs_review", "A platform administrator approves the new reads, then sets it up again"+both
	case err != nil || !enabled || !s.hasRule(nr):
		st.State, st.NextStep = "incomplete", "Set it up again"+both+": a read is not switched on, or the tenant's allow rule is missing"
	case kind != "" && kind != o.pk.Connection.Host.Target && s.firstExact(o.pk, tenantID, c.EnvironmentID, kind, nil) == "" &&
		len(s.suffixes(o.pk, tenantID, c.EnvironmentID, kind, nil)) == 0:
		st.State, st.NextStep = "needs_targets", "Pick at least one "+kind+" the tenant may use"+both
	case !verified:
		st.State, st.NextStep = "not_verified", "Check that the connection works"+both
	case c.LastHealthStatus == storage.HealthHealthy:
		st.State, st.NextStep = "connected", "Nothing to do"
	default:
		st.State, st.NextStep = "verify_failed", "The last check failed: check the secret and the host, then check the connection again"+both
	}
	if st.ExpiryState == "expiring" || st.ExpiryState == "expired" {
		if st.State == "connected" {
			st.NextStep = ""
		} else {
			st.NextStep += "; "
		}
		st.NextStep += "the secret " + map[string]string{"expiring": "expires soon", "expired": "has expired"}[st.ExpiryState] +
			": replace it with " + connect + " --rotate, or Replace secret in the admin UI"
		st.NextStep = sentence(st.NextStep)
	}
	return withPlatformHint(st, s, o.pk.ID)
}

// withPlatformHint adds PlatformRuleHint to a status's next step when the
// platform's policy has no rule for the pack: whatever else is done, every
// command of the pack is refused until one is added.
func withPlatformHint(st OnboardingStatus, s *situation, packID string) OnboardingStatus {
	if !s.platformMissing {
		return st
	}
	if st.State == "connected" || st.NextStep == "" {
		st.NextStep = sentence(PlatformRuleHint(packID))
		return st
	}
	st.NextStep += "; " + PlatformRuleHint(packID)
	return st
}

// PlatformRuleHint says what to do when the platform's policy has no rule
// for a pack: the platform policy written on a core's first start allows
// every command of the packs loaded then, so a pack loaded later is refused
// by the platform layer until a platform administrator adds a rule. Policy
// is never widened automatically; the hint names the command (the core's
// refusals and the onboarding status's next step both use it).
func PlatformRuleHint(packID string) string {
	return fmt.Sprintf("the platform policy has no rule for pack %s (a pack loaded after the core's first start gets none), so every %s command is refused; a platform administrator allows it with: tg admin policy rule add --platform --effect allow --pack %s --command \"*\" --reason \"<why>\"",
		packID, packID, packID)
}

// secretsWord names a reference's variables for a person: "secret A", or
// "secrets A, B and C".
func secretsWord(vars []string) string {
	switch len(vars) {
	case 0:
		return "secrets"
	case 1:
		return "secret " + vars[0]
	}
	return "secrets " + strings.Join(vars[:len(vars)-1], ", ") + " and " + vars[len(vars)-1]
}

// optionalWord names a pack's optional variables with their verb: "A is",
// or "A and B are" (D126).
func optionalWord(vars []string) string {
	switch len(vars) {
	case 0:
		return "credential variables are"
	case 1:
		return vars[0] + " is"
	}
	return strings.Join(vars[:len(vars)-1], ", ") + " and " + vars[len(vars)-1] + " are"
}

// sentence starts s with a capital letter.
func sentence(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
