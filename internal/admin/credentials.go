package admin

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Credential references (decision D52). A reference names where
// a connection's secrets are and which variables it supplies to the
// connection's MCP server; the API never returns a secret, and the database
// never holds one. Two providers hold secrets: os_store (the Windows
// Credential Manager, written through PUT .../secrets/{variable}, one entry
// per variable under a name derived from the reference's id) and env_file
// (variables read from a file the reference names, which a person keeps).

// credentialBody is the body that creates a reference.
type credentialBody struct {
	Provider  string   `json:"provider"`
	File      *string  `json:"file"`
	Variables []string `json:"variables"`
	Reason    string   `json:"reason"`
}

func (a *API) listCredentials(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	var rows []*storage.CredentialRef
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		all, err := tx.Tenant(req.tenant.ID).ListCredentialRefs()
		if err != nil {
			return err
		}
		for _, c := range all {
			if c.ID > after {
				rows = append(rows, c)
			}
			if len(rows) > n {
				break
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, credentialView, func(c *storage.CredentialRef) string { return c.ID }), nil
}

// checkVariables checks a reference's variable names: one to MaxVariables
// names a server could read from its environment, each once, never PATH.
func checkVariables(vars []string) error {
	if len(vars) == 0 || len(vars) > credential.MaxVariables {
		return errf(http.StatusUnprocessableEntity, "invalid_variables", "variables must list from 1 to %d names", credential.MaxVariables)
	}
	seen := map[string]bool{}
	for _, v := range vars {
		switch {
		case !credential.VariableRe.MatchString(v) || len(v) > 128:
			return errf(http.StatusUnprocessableEntity, "invalid_variables", "%q is not a variable name (capitals, digits and _, not starting with a digit)", printable(v))
		case v == "PATH":
			return errf(http.StatusUnprocessableEntity, "invalid_variables", "PATH is never a credential")
		case seen[v]:
			return errf(http.StatusUnprocessableEntity, "invalid_variables", "%s is listed twice", v)
		}
		seen[v] = true
	}
	return nil
}

func (a *API) createCredential(req *request) (int, any, error) {
	var b credentialBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	c, err := a.newCredentialRef(&b)
	if err != nil {
		return 0, nil, err
	}
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		return insertCredentialRef(tx.Tenant(req.tenant.ID), req, c, b.Reason)
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, credentialView(c), nil
}

// newCredentialRef checks a new reference's provider, file and variables
// and builds it, not yet stored. The admin route and onboarding both
// make their references with it, so the two check the same things.
func (a *API) newCredentialRef(b *credentialBody) (*storage.CredentialRef, error) {
	c := &storage.CredentialRef{ID: ids.New(), Provider: b.Provider}
	switch b.Provider {
	case storage.ProviderOSStore:
		if a.docker {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_provider", "%s", dockerProviders)
		}
		if b.File != nil {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_field", "an os_store reference names no file; its entries are named after the reference")
		}
		// The entries' names come from the reference's own id, so a
		// reference can never name another program's credential.
		c.Locator = credential.Target(c.ID, "")
	case storage.ProviderVolumeStore:
		if !a.docker {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_provider", "volume_store keeps secrets in a container's volume and is for a core in a container (docker mode) only; in local mode use os_store or env_file")
		}
		if b.File != nil {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_field", "a volume_store reference names no file; its entries are named after the reference")
		}
		// As os_store: the entries' names come from the reference's own id.
		c.Locator = credential.Target(c.ID, "")
	case storage.ProviderEnvFile:
		if b.File == nil {
			return nil, errf(http.StatusUnprocessableEntity, "missing_field", "an env_file reference needs file: the env file's absolute path")
		}
		path, err := credential.CheckEnvFile(*b.File, a.envFileDirs)
		if err != nil {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_file", "%v", err)
		}
		c.Locator = path // in this platform's form (C:/envs/x.env is stored with backslashes on Windows)
	default:
		if a.docker {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_provider", "%s", dockerProviders)
		}
		return nil, errf(http.StatusUnprocessableEntity, "invalid_provider", "provider must be os_store or env_file (a connection without one uses the host provider, which holds nothing)")
	}
	if err := checkVariables(b.Variables); err != nil {
		return nil, err
	}
	c.Variables = append([]string(nil), b.Variables...)
	sort.Strings(c.Variables)
	return c, nil
}

// insertCredentialRef stores a new reference with its audit event, inside
// the caller's write transaction.
func insertCredentialRef(ts storage.TenantScope, req *request, c *storage.CredentialRef, reason string) error {
	if err := ts.InsertCredentialRef(c); err != nil {
		return err
	}
	return ts.AppendAudit(audit(req, storage.ActionCredentialCreate, "credential_ref", c.ID, nil, credentialView(c), reason))
}

// secretBody is the body that sets one secret. The value is never logged,
// stored in the database, put in an audit event or returned. ExpiresAt
// (decision D72) is optional: a date the person enters, never
// read from the secret; left out, the reference keeps the expiry it has,
// and "" clears it.
type secretBody struct {
	Value     string  `json:"value"`
	Reason    string  `json:"reason"`
	ExpiresAt *string `json:"expires_at"`
}

// MaxExpiryDays is how far ahead a person-entered expiry may lie.
const MaxExpiryDays = 3660

// parseExpiry reads a person-entered expiry date (YYYY-MM-DD, D72): the
// start of that day in UTC, after today and at most MaxExpiryDays ahead.
// "" is no expiry (nil).
func parseExpiry(s string, now time.Time) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	d, err := time.Parse(time.DateOnly, s)
	today := now.UTC().Truncate(24 * time.Hour)
	switch {
	case err != nil:
		return nil, errf(http.StatusUnprocessableEntity, "invalid_expiry", "expires_at is a date written YYYY-MM-DD, or \"\" for none")
	case !d.After(today):
		return nil, errf(http.StatusUnprocessableEntity, "invalid_expiry", "expires_at must be a day after today")
	case d.After(today.AddDate(0, 0, MaxExpiryDays)):
		return nil, errf(http.StatusUnprocessableEntity, "invalid_expiry", "expires_at may be at most %d days ahead", MaxExpiryDays)
	}
	return &d, nil
}

// decodeSecret decodes a secret's body like decode, but never echoes the
// decoder's error, which can quote the body.
func decodeSecret(req *request, v *secretBody) error {
	mt, _, err := mime.ParseMediaType(req.r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return errf(http.StatusUnsupportedMediaType, "unsupported_media_type", "the body must be application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, req.r.Body, 64*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		return errf(http.StatusBadRequest, "invalid_body", "the body is not valid: it takes value and reason, and optionally expires_at, as strings")
	}
	return nil
}

func (a *API) setCredentialSecret(req *request) (int, any, error) {
	var b secretBody
	if err := decodeSecret(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if err := credential.CheckSecret(b.Value); err != nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_secret", "%v", err)
	}
	var expires *time.Time
	if b.ExpiresAt != nil {
		var err error
		if expires, err = parseExpiry(*b.ExpiresAt, req.now); err != nil {
			return 0, nil, err
		}
	}
	variable := req.params["variable"]
	var c *storage.CredentialRef
	var store credential.Store
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		var err error
		c, err = ts.GetCredentialRef(req.params["credential_id"])
		if errors.Is(err, storage.ErrNotFound) {
			return notFoundErr("credential_not_found", "credential reference")
		}
		if err != nil {
			return err
		}
		if c.RemovedAt != nil {
			return errf(http.StatusConflict, "credential_removed", "the credential reference was removed")
		}
		if store, err = a.storeFor(c.Provider); err != nil {
			return err
		}
		found := false
		for _, v := range c.Variables {
			found = found || v == variable
		}
		if !found {
			return errf(http.StatusUnprocessableEntity, "unknown_variable", "the reference does not supply %s; its variables are %s", printable(variable), strings.Join(c.Variables, ", "))
		}
		before := credentialView(c)
		now := req.now
		c.RotatedAt = &now
		after := map[string]any{"variable": variable, "rotated_at": now}
		if b.ExpiresAt != nil {
			c.ExpiresAt = expires
			after["expires_at"] = expires
		}
		if err := ts.UpdateCredentialRef(c); err != nil {
			return err
		}
		return ts.AppendAudit(audit(req, storage.ActionCredentialSecretSet, "credential_ref", c.ID, before, after, b.Reason))
	})
	if err != nil {
		return 0, nil, err
	}
	// The record first, then the store (data-model.md section 18): a
	// failed commit writes no secret, so a secret is never set without its
	// record. When the store then refuses, a second record says so.
	if err := store.Set(credential.Target(c.ID, variable), b.Value); err != nil {
		werr := a.db.Write(req.ctx, func(tx storage.Tx) error {
			return tx.Tenant(req.tenant.ID).AppendAudit(audit(req, storage.ActionCredentialSecretSetFailed, "credential_ref", c.ID, nil,
				map[string]any{"variable": variable}, b.Reason))
		})
		if werr != nil {
			a.logger.Printf("recording that the credential store refused %s of %s: %v", variable, c.ID, werr)
		}
		return 0, nil, errf(http.StatusBadGateway, "store_failed", "the credential store refused the secret (recorded as credential_ref.secret.set_failed): %v", err)
	}
	return http.StatusOK, credentialView(c), nil
}

func (a *API) removeCredential(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	var c *storage.CredentialRef
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		var err error
		c, err = ts.GetCredentialRef(req.params["credential_id"])
		if errors.Is(err, storage.ErrNotFound) {
			return notFoundErr("credential_not_found", "credential reference")
		}
		if err != nil {
			return err
		}
		if c.RemovedAt != nil {
			return errf(http.StatusConflict, "credential_removed", "the credential reference is already removed")
		}
		conns, err := ts.ConnectionsUsingCredential(c.ID)
		if err != nil {
			return err
		}
		for _, conn := range conns {
			if conn.Status == storage.StatusActive {
				return errf(http.StatusConflict, "credential_in_use", "active connection %s uses it; give the connection another or disable it first", conn.Name)
			}
		}
		if c.Provider == storage.ProviderOSStore && a.creds == nil || c.Provider == storage.ProviderVolumeStore && a.volume == nil {
			return errf(http.StatusServiceUnavailable, "store_unavailable", "this core has no credential store")
		}
		before := credentialView(c)
		now := req.now
		c.RemovedAt = &now
		if err := ts.UpdateCredentialRef(c); err != nil {
			return err
		}
		return ts.AppendAudit(audit(req, storage.ActionCredentialRemove, "credential_ref", c.ID, before, credentialView(c), b.Reason))
	})
	if err != nil {
		return 0, nil, err
	}
	// The removal is committed first, then the entries are deleted
	// (data-model.md section 18): a failed commit deletes nothing, so no
	// entry is ever gone behind a reference that still looks active. An
	// entry the store will not delete is left behind a removed reference,
	// which nothing reads again; the answer names it.
	if c.Provider == storage.ProviderOSStore || c.Provider == storage.ProviderVolumeStore {
		store := a.creds
		if c.Provider == storage.ProviderVolumeStore {
			store = a.volume
		}
		var left []string
		for _, v := range c.Variables {
			if err := store.Delete(credential.Target(c.ID, v)); err != nil {
				left = append(left, credential.Target(c.ID, v))
			}
		}
		if len(left) > 0 {
			a.logger.Printf("credential reference %s is removed; the store kept %s", c.ID, strings.Join(left, ", "))
			return 0, nil, errf(http.StatusBadGateway, "store_failed", "the reference is removed and will not be used again, but the credential store kept %s; delete it there by hand", strings.Join(left, ", "))
		}
	}
	return http.StatusOK, credentialView(c), nil
}

// checkConnectionCredential checks that a reference may serve a connection
// of a pack: it is the tenant's and not removed; a CLI pack with no
// credential variables takes only the host provider (its CLI uses the
// developer's own login in local mode); an MCP pack, or a CLI pack that
// declares credential variables (rd, gcx), takes a reference whose every
// variable the pack allows and that supplies every variable the pack
// requires.
func (a *API) checkConnectionCredential(pk *pack.Pack, c *storage.CredentialRef) error {
	if c.RemovedAt != nil {
		return errf(http.StatusConflict, "credential_removed", "credential reference %s was removed", c.ID)
	}
	if a.docker {
		return checkContainerCredential(pk, c)
	}
	if !pk.HasCredentialVariables() {
		if c.Provider != storage.ProviderHost {
			return errf(http.StatusUnprocessableEntity, "credential_not_applicable", "pack %s runs a CLI with the developer's own login in local mode; its connections take no credential reference", pk.ID)
		}
		return nil
	}
	for _, v := range c.Variables {
		if !pk.CredentialVariable(v) {
			return errf(http.StatusUnprocessableEntity, "credential_not_applicable", "credential reference %s supplies %s, which pack %s does not take", c.ID, v, pk.ID)
		}
	}
	var missing []string
	for _, v := range pk.Connection.Credential.Variables {
		has := false
		for _, have := range c.Variables {
			has = has || have == v
		}
		if !has {
			missing = append(missing, v)
		}
	}
	if len(missing) > 0 {
		return errf(http.StatusUnprocessableEntity, "credential_not_applicable", "pack %s needs %s, which credential reference %s does not supply", pk.ID, strings.Join(missing, ", "), c.ID)
	}
	return checkOneOf(pk, c)
}

// checkOneOf refuses a reference that does not supply exactly one whole set
// of a pack that takes one of several (gcx).
func checkOneOf(pk *pack.Pack, c *storage.CredentialRef) error {
	if why := pk.OneOfProblem(c.Variables); why != "" {
		return errf(http.StatusUnprocessableEntity, "credential_not_applicable", "credential reference %s cannot serve a %s connection: %s", c.ID, pk.ID, why)
	}
	return nil
}

// dockerProviders is what a core in a container says about providers.
const dockerProviders = "in a core in a container (docker mode) provider must be volume_store (secrets set with tg admin credential set, kept in the container's volume) or env_file (a file in a folder mounted into the container and listed under credentials.env_file_dirs); the host provider and os_store (the Windows Credential Manager) are not available there"

// storeFor is the store a reference's provider keeps its secrets in:
// os_store's in local mode, volume_store's in docker mode. Any other
// provider, or one the core's mode does not offer, has none.
func (a *API) storeFor(provider string) (credential.Store, error) {
	var store credential.Store
	switch {
	case provider == storage.ProviderOSStore && !a.docker:
		store = a.creds
	case provider == storage.ProviderVolumeStore && a.docker:
		store = a.volume
	case provider == storage.ProviderOSStore || provider == storage.ProviderVolumeStore:
		return nil, errf(http.StatusConflict, "provider_not_available", "an %s reference cannot be used in this core's mode; %s", provider, modeProviders(a.docker))
	default:
		kind := "os_store"
		if a.docker {
			kind = "volume_store"
		}
		return nil, errf(http.StatusConflict, "provider_has_no_store", "only an %s reference keeps secrets in the gateway's store; an %s reference reads them from where it names", kind, provider)
	}
	if store == nil {
		return nil, errf(http.StatusServiceUnavailable, "store_unavailable", "this core has no credential store")
	}
	return store, nil
}

// modeProviders names the provider that keeps secrets in a mode.
func modeProviders(docker bool) string {
	if docker {
		return "a core in a container (docker mode) keeps them in volume_store"
	}
	return "a local core keeps them in os_store"
}

// containerNeeds names what a pack's connection needs from its reference in
// a container.
func containerNeeds(pk *pack.Pack) string {
	if req := pk.ContainerRequired(); len(req) > 0 {
		return strings.Join(req, ", ")
	}
	if needs := pk.CredentialNeeds(); needs != "" {
		return needs
	}
	return "its credential variables"
}

// checkContainerCredential is checkConnectionCredential in a core in a
// container (docker mode): the pack must be available there, the
// reference must be one the developer supplies (volume_store or env_file;
// never host or os_store), every variable it supplies must be one the pack
// takes there, and it must supply every one the pack needs: the pack's
// credential variables, or for a CLI pack that declares none, its isolated
// route's secret variable.
func checkContainerCredential(pk *pack.Pack, c *storage.CredentialRef) error {
	if why := pk.ContainerProblem(); why != "" {
		return errf(http.StatusUnprocessableEntity, "not_in_container", "%s", why)
	}
	// A pack whose credential variables are all optional (D126): a
	// connection that gives none keeps the host reference, which holds
	// nothing, so its backend gets no secret.
	if pk.RequiresNoCredential() && c.Provider == storage.ProviderHost && len(c.Variables) == 0 {
		return nil
	}
	if c.Provider != storage.ProviderVolumeStore && c.Provider != storage.ProviderEnvFile {
		return errf(http.StatusUnprocessableEntity, "credential_not_applicable", "credential reference %s uses the %s provider; %s", c.ID, c.Provider, dockerProviders)
	}
	for _, v := range c.Variables {
		if !pk.ContainerVariable(v) {
			return errf(http.StatusUnprocessableEntity, "credential_not_applicable", "credential reference %s supplies %s, which pack %s does not take in a container (it takes %s)", c.ID, v, pk.ID, containerNeeds(pk))
		}
	}
	var missing []string
	for _, v := range pk.ContainerRequired() {
		has := false
		for _, have := range c.Variables {
			has = has || have == v
		}
		if !has {
			missing = append(missing, v)
		}
	}
	if len(missing) > 0 {
		return errf(http.StatusUnprocessableEntity, "credential_not_applicable", "pack %s needs %s, which credential reference %s does not supply", pk.ID, strings.Join(missing, ", "), c.ID)
	}
	return checkOneOf(pk, c)
}

// printable cuts a caller's text for a message and drops control
// characters.
func printable(s string) string {
	if len(s) > 80 {
		s = s[:80] + "..."
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
