package export

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Event names (D103).
const (
	EventExecution = "tg.execution"
	EventAudit     = "tg.audit"
)

// FreeFormValue is how one free-form value is shipped in tg.arguments
// (D106): its length in UTF-8 bytes and its HMAC, never its text. A value
// the rebuilt list joined to its flag (--query=-x, because it starts with a
// dash) keeps the flag: --query=len=<n> hmac=<hex>.
func FreeFormValue(key []byte, tenantID, value string) string {
	return fmt.Sprintf("len=%d hmac=%s", len(value), FreeFormHMAC(key, tenantID, value))
}

// FreeFormHMAC is HMAC-SHA-256, keyed with the installation's export key
// (D110), over the tenant id, a zero byte and the value as the execution
// log holds it (after redaction), in lower-case hex. Anyone with the key
// and the local row can recompute it to match a shipped record to its row;
// without the key the text cannot be recovered or guessed offline.
func FreeFormHMAC(key []byte, tenantID, value string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(tenantID))
	m.Write([]byte{0})
	m.Write([]byte(value))
	return hex.EncodeToString(m.Sum(nil))
}

// ShippedArguments is the execution's argument list as shipped: the
// redacted list the row holds, with each free-form position replaced by
// FreeFormValue.
func ShippedArguments(key []byte, e *storage.Execution) []string {
	out := append([]string(nil), e.Arguments...)
	for _, i := range e.FreeFormPositions {
		if i < 0 || i >= len(out) {
			continue
		}
		a := out[i]
		if strings.HasPrefix(a, "-") {
			// --flag=value: a free-form value that starts with a dash. A
			// separate value never starts with one (grammar.rebuild).
			if name, val, ok := strings.Cut(a, "="); ok {
				out[i] = name + "=" + FreeFormValue(key, e.TenantID, val)
				continue
			}
		}
		out[i] = FreeFormValue(key, e.TenantID, a)
	}
	return out
}

// ShippedContent is the execution's content column as shipped (D146, D106):
// for each content value its flag, its length and an HMAC over its digest
// (FreeFormHMAC of the row's "sha256:..." text), never the plain digest, so
// a receiver without the key cannot test a guess of the text against it:
// "--description len=<n> hmac=<hex>", and for a file (D153) " file=in" or
// " file=out" after it (never its name). Anyone with the key and the local
// row can recompute it.
func ShippedContent(key []byte, e *storage.Execution) []string {
	if len(e.Content) == 0 {
		return nil
	}
	out := make([]string, 0, len(e.Content))
	for _, c := range e.Content {
		s := fmt.Sprintf("%s len=%d hmac=%s", c.Flag, c.Bytes, FreeFormHMAC(key, e.TenantID, c.SHA256))
		if c.File {
			// D153: a file, either way; its name and text never ship.
			s += " file=" + c.Direction
		}
		out = append(out, s)
	}
	return out
}

// collector is the provider's one processor: it keeps what is emitted so the
// shipper can hand the batch to the exporter itself. There is no queue and
// no batch processor (D107): records exist only while one batch is built.
type collector struct{ recs []sdklog.Record }

func (c *collector) Enabled(context.Context, sdklog.EnabledParameters) bool { return true }
func (c *collector) OnEmit(_ context.Context, r *sdklog.Record) error {
	c.recs = append(c.recs, r.Clone())
	return nil
}
func (c *collector) Shutdown(context.Context) error   { return nil }
func (c *collector) ForceFlush(context.Context) error { return nil }

// take returns the records collected and starts again.
func (c *collector) take() []sdklog.Record {
	out := c.recs
	c.recs = nil
	return out
}

func str(attrs []attribute.KeyValue, key, v string) []attribute.KeyValue {
	if v == "" {
		return attrs
	}
	return append(attrs, attribute.String(key, v))
}

// executionRecord is one execution as an OpenTelemetry log record (D103,
// D106, D109): its start as the timestamp, its fields as tg. attributes,
// the arguments with free-form values replaced, a write's content values as
// a length and an HMAC (tg.content) and its result_ref (D146), and never
// request_hash (a plain SHA-256 that includes the free-form values), a
// content value's plain digest, result_url or the error text.
// agentKind is the client kind of the execution's session.
func executionRecord(key []byte, e *storage.Execution, agentKind string) otellog.Record {
	var r otellog.Record
	r.SetEventName(EventExecution)
	r.SetTimestamp(e.StartedAt)
	r.SetSeverity(otellog.SeverityInfo)
	r.SetSeverityText("INFO")
	body := strings.TrimSpace(strings.Join([]string{e.PackID, e.CommandPath, e.Decision, e.Status}, " "))
	r.SetBody(attribute.StringValue(body))
	a := []attribute.KeyValue{
		attribute.String("event.name", EventExecution),
		attribute.Int64("tg.seq", e.Seq),
		attribute.String("tg.execution.id", e.ID),
		attribute.String("tg.trace_id", e.TraceID),
		attribute.String("tg.tenant.id", e.TenantID),
	}
	a = str(a, "tg.person.id", e.PersonID)
	a = str(a, "tg.session.id", e.SessionID)
	a = str(a, "tg.scope.id", e.ScopeID)
	a = str(a, "tg.agent.kind", agentKind)
	a = str(a, "tg.pack", e.PackID)
	a = str(a, "tg.command", e.CommandPath)
	a = str(a, "tg.connection.id", e.ConnectionID)
	a = str(a, "tg.environment.id", e.EnvironmentID)
	a = str(a, "tg.backend_version.id", e.BackendVersionID)
	a = str(a, "tg.target.kind", e.TargetKind)
	a = str(a, "tg.target", e.Target)
	a = str(a, "tg.secondary_target.kind", e.SecondaryTargetKind)
	a = str(a, "tg.secondary_target", e.SecondaryTarget)
	a = str(a, "tg.operation", e.Operation)
	a = str(a, "tg.risk", e.Risk)
	if e.Arguments != nil {
		a = append(a, attribute.StringSlice("tg.arguments", ShippedArguments(key, e)))
	}
	if c := ShippedContent(key, e); c != nil {
		a = append(a, attribute.StringSlice("tg.content", c))
	}
	a = str(a, "tg.result_ref", e.ResultRef)
	// D153: the approval the run used, and a dry run (left out when not).
	a = str(a, "tg.approval_id", e.ApprovalID)
	if e.DryRun {
		a = append(a, attribute.Bool("tg.dry_run", true))
	}
	a = append(a, attribute.String("tg.decision", e.Decision), attribute.String("tg.decision.source", e.DecisionSource),
		attribute.String("tg.decision.reason", e.DecisionReason))
	a = str(a, "tg.policy_version.id", e.PolicyVersionID)
	a = str(a, "tg.rule.id", e.RuleID)
	a = str(a, "tg.whitelist_entry.id", e.WhitelistEntryID)
	a = str(a, "tg.secondary_whitelist_entry.id", e.SecondaryWhitelistEntryID)
	a = append(a,
		attribute.String("tg.status", e.Status),
		attribute.Int64("tg.exit_code", int64(e.ExitCode)),
		attribute.Int64("tg.gateway_ms", e.GatewayMS),
		attribute.Int64("tg.backend_ms", e.BackendMS),
		attribute.Int64("tg.result_bytes", e.ResultBytes),
		attribute.Bool("tg.truncated", e.Truncated),
		attribute.Bool("tg.cache_hit", e.CacheHit),
	)
	r.AddAttributes(a...)
	return r
}

// auditRecord is one audit event as an OpenTelemetry log record (D109):
// seq, id, hash and prev_hash, so a receiver sees a gap or a truncation
// (threat model C4), the tenant, the actor's person id, the action, the
// object and the reason. Never the before and after images, never a
// display name.
func auditRecord(e *storage.AuditEvent) otellog.Record {
	var r otellog.Record
	r.SetEventName(EventAudit)
	r.SetTimestamp(e.At)
	r.SetSeverity(otellog.SeverityInfo)
	r.SetSeverityText("INFO")
	r.SetBody(attribute.StringValue(e.Action + " " + e.ObjectKind + " " + e.ObjectID))
	a := []attribute.KeyValue{
		attribute.String("event.name", EventAudit),
		attribute.Int64("tg.audit.seq", e.Seq),
		attribute.String("tg.audit.id", e.ID),
		attribute.String("tg.audit.hash", e.Hash),
		attribute.String("tg.audit.prev_hash", e.PrevHash),
	}
	a = str(a, "tg.tenant.id", e.TenantID)
	a = str(a, "tg.person.id", e.ActorPersonID)
	a = append(a,
		attribute.String("tg.audit.action", e.Action),
		attribute.String("tg.audit.object.kind", e.ObjectKind),
		attribute.String("tg.audit.object.id", e.ObjectID),
		attribute.String("tg.audit.reason", e.Reason),
	)
	r.AddAttributes(a...)
	return r
}
