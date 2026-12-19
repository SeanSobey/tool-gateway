package admin

import (
	"net/http"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Approvals (decision D153; architecture.md section 9, "Approvals"):
// the routes under /me/approvals that tg approvals and tg approve call. A
// write whose policy needs a person's approval does not run the first time:
// the core stores a pending request and answers exit 125. A person reads it
// here and approves or rejects it; the agent then runs the same command
// again. Every route refuses a scope token (ScopeRefused): a scope never
// approves. The approver is the person who made the request or an
// administrator of its tenant; anyone else is told no such request exists.
// The core answers them (Approvals), in the tenant of the caller's session.

// Approvals answers the approval routes. The core implements it.
type Approvals interface {
	// ListApprovals returns the requests the caller may decide in the
	// session's tenant (their own; every person's for a tenant
	// administrator), newest first, in a state ("" for every state), after
	// the cursor before, at most limit+1 of them. Expired requests are
	// marked expired first.
	ListApprovals(r *http.Request, state, before string, limit int) ([]ApprovalView, error)
	// GetApproval returns one request; for a pending one, with the clear
	// arguments and the text of each content value, checked against the
	// request's hashes first (a mismatch is a Refusal, approval_content_changed).
	GetApproval(r *http.Request, id string) (*ApprovalView, error)
	// DecideApproval approves or rejects a pending request; approving
	// checks the kept content as GetApproval does.
	DecideApproval(r *http.Request, id string, approve bool, reason string) (*ApprovalView, error)
}

// ApprovalView is an approval request as the API shows it.
type ApprovalView struct {
	ID                  string     `json:"id"`
	Tenant              NamedRef   `json:"tenant"`
	Person              PersonName `json:"person"`
	Profile             *NamedRef  `json:"profile"`
	State               string     `json:"state"`
	PackID              string     `json:"pack_id"`
	Command             string     `json:"command"`
	CommandPath         string     `json:"command_path"`
	Risk                *string    `json:"risk"`
	Client              *string    `json:"client"`
	RuleID              *string    `json:"rule_id"`
	PolicyVersionID     *string    `json:"policy_version_id"`
	RequestHash         string     `json:"request_hash"`
	TargetKind          *string    `json:"target_kind"`
	Target              *string    `json:"target"`
	SecondaryTargetKind *string    `json:"secondary_target_kind"`
	SecondaryTarget     *string    `json:"secondary_target"`
	Arguments           []string   `json:"arguments"`
	// RequestArguments are the rebuilt arguments in clear, as the request
	// hash covers them (content values in full): in GetApproval's answer for
	// a pending request, once checked against the hash; null otherwise. The
	// execution log keeps them redacted (Arguments).
	RequestArguments []string              `json:"request_arguments"`
	Content          []ApprovalContentView `json:"content"`
	// Environment is the environment the request runs in (null for a pack
	// without environments); Connection the connection, with its host (a
	// twg site, a GitLab host).
	Environment      *EnvironmentRef    `json:"environment"`
	Connection       ApprovalConnection `json:"connection"`
	BackendVersionID *string            `json:"backend_version_id"`
	CreatedAt        time.Time          `json:"created_at"`
	ExpiresAt        time.Time          `json:"expires_at"`
	DecidedAt        *time.Time         `json:"decided_at"`
	DecidedBy        *string            `json:"decided_by"`
	Reason           *string            `json:"reason"`
	UsedAt           *time.Time         `json:"used_at"`
	ExecutionID      *string            `json:"execution_id"`
}

// ApprovalConnection names the connection a request runs on.
type ApprovalConnection struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
	Host *string `json:"host"`
}

// ApprovalContentView is one content value of a request: its flag, length
// and SHA-256, and, in GetApproval's answer while the request is pending,
// its text (null otherwise). Text is the value exactly as it would be sent;
// a client escapes control and bidirectional characters before showing it.
type ApprovalContentView struct {
	Flag   string  `json:"flag"`
	Bytes  int     `json:"bytes"`
	SHA256 string  `json:"sha256"`
	File   bool    `json:"file"`
	Name   *string `json:"name"`
	Text   *string `json:"text"`
}

// ApprovalViewOf builds the view of a request. names gives display names
// and labels; content texts, when given, are by position.
func ApprovalViewOf(a *storage.ApprovalRequest, tenant NamedRef, person PersonName, profile *NamedRef, word string,
	env *EnvironmentRef, conn ApprovalConnection, texts []*string) ApprovalView {
	v := ApprovalView{ID: a.ID, Tenant: tenant, Person: person, Profile: profile, State: a.State, PackID: a.PackID, Command: word,
		CommandPath: a.CommandPath, Risk: nstr(a.Risk), Client: nstr(a.Client), RuleID: nstr(a.RuleID), PolicyVersionID: nstr(a.PolicyVersionID),
		RequestHash: a.RequestHash, TargetKind: nstr(a.TargetKind), Target: nstr(a.Target), SecondaryTargetKind: nstr(a.SecondaryTargetKind),
		SecondaryTarget: nstr(a.SecondaryTarget), Arguments: a.Arguments, Content: []ApprovalContentView{}, Environment: env, Connection: conn,
		BackendVersionID: nstr(a.BackendVersionID), CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, DecidedAt: a.DecidedAt,
		DecidedBy: nstr(a.DecidedBy), Reason: nstr(a.Reason), UsedAt: a.UsedAt, ExecutionID: nstr(a.ExecutionID)}
	if v.Arguments == nil {
		v.Arguments = []string{}
	}
	for i, c := range a.Content {
		cv := ApprovalContentView{Flag: c.Flag, Bytes: c.Bytes, SHA256: c.SHA256, File: c.File, Name: nstr(c.Name)}
		if i < len(texts) {
			cv.Text = texts[i]
		}
		v.Content = append(v.Content, cv)
	}
	return v
}

// approvalStates are the states a list may filter on.
var approvalStates = storage.ApprovalStates

func (a *API) approvals() (Approvals, error) {
	if a.approvalsFn == nil {
		return nil, errf(http.StatusNotImplemented, "not_available", "approvals are not available")
	}
	return a.approvalsFn, nil
}

func (a *API) listApprovals(req *request) (int, any, error) {
	ap, err := a.approvals()
	if err != nil {
		return 0, nil, err
	}
	q, err := params(req, "state", "cursor", "limit")
	if err != nil {
		return 0, nil, err
	}
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	before, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	state := q.Get("state")
	if state != "" && !contains(approvalStates, state) {
		return 0, nil, errf(http.StatusBadRequest, "invalid_parameter", "state must be one of %s", strings.Join(approvalStates, ", "))
	}
	rows, err := ap.ListApprovals(req.r, state, before, n)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(v ApprovalView) ApprovalView { return v }, func(v ApprovalView) string { return v.ID }), nil
}

func (a *API) getApproval(req *request) (int, any, error) {
	ap, err := a.approvals()
	if err != nil {
		return 0, nil, err
	}
	if _, err := params(req); err != nil {
		return 0, nil, err
	}
	v, err := ap.GetApproval(req.r, req.params["approval_id"])
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

type approvalDecisionBody struct {
	Reason string `json:"reason"`
}

// approveApproval approves a pending request; a reason is optional.
func (a *API) approveApproval(req *request) (int, any, error) {
	return a.decideApproval(req, true)
}

// rejectApproval rejects a pending request; a reason is required.
func (a *API) rejectApproval(req *request) (int, any, error) {
	return a.decideApproval(req, false)
}

func (a *API) decideApproval(req *request, approve bool) (int, any, error) {
	ap, err := a.approvals()
	if err != nil {
		return 0, nil, err
	}
	if _, err := params(req); err != nil {
		return 0, nil, err
	}
	var b approvalDecisionBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	reason := ""
	if approve {
		if reason, err = optionalReason(b.Reason); err != nil {
			return 0, nil, err
		}
	} else {
		if err := checkReason(b.Reason); err != nil {
			return 0, nil, err
		}
		if reason, err = optionalReason(b.Reason); err != nil {
			return 0, nil, err
		}
	}
	v, err := ap.DecideApproval(req.r, req.params["approval_id"], approve, reason)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}
