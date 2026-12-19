package export

import (
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-logr/logr"

	"github.com/SeanSobey/tool-gateway/internal/redact"
)

// errorLog writes the export's own failures and the OpenTelemetry SDK's
// errors and messages to core.log: each line with every secret it knows of
// (header values, the HMAC key) replaced, then the redaction patterns
// applied, and at most one line per kind a minute (D105).
type errorLog struct {
	logger *log.Logger
	now    func() time.Time

	mu      sync.Mutex
	secrets []string
	last    map[string]time.Time
	quiet   map[string]int
}

// logEvery is how often one kind of line may be written.
const logEvery = time.Minute

func newErrorLog(logger *log.Logger, now func() time.Time) *errorLog {
	return &errorLog{logger: logger, now: now, last: map[string]time.Time{}, quiet: map[string]int{}}
}

// setSecrets replaces the values masked in every line: each whole value,
// and each part of it, of eight characters or more (a header "Bearer
// <token>" masks the token alone too). A shorter value is not masked: a
// Loki tenant header "1" would otherwise mask every 1 in every line, and
// the exporter never puts a header value in an error anyway.
func (l *errorLog) setSecrets(values ...string) {
	var out []string
	for _, v := range values {
		if len(v) < 8 {
			continue
		}
		out = append(out, v)
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' || r == ';' || r == ':' || r == '=' }) {
			if len(part) >= 8 && part != v {
				out = append(out, part)
			}
		}
	}
	// Longest first, so a value is masked before a part of it.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && len(out[j]) > len(out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	l.mu.Lock()
	l.secrets = out
	l.mu.Unlock()
}

// Redact is the one sanitiser for every error text the export keeps or
// writes (the cursor's last error, core.log, an audit event's image): it
// masks the known secrets, applies the redaction patterns, replaces
// invalid UTF-8, and turns every rune that is not printable (control,
// bidirectional formatting, line and paragraph separators, tag and other
// format characters, unassigned ones) into a space, so text from an
// endpoint's answer can neither forge a log line nor hide or reorder text;
// then it caps the length.
func (l *errorLog) Redact(s string) string {
	l.mu.Lock()
	secrets := l.secrets
	l.mu.Unlock()
	for _, v := range secrets {
		s = strings.ReplaceAll(s, v, redact.Mask)
	}
	s = redact.Value(strings.ToValidUTF8(s, "?"))
	s = strings.Map(func(r rune) rune {
		if r != ' ' && !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
	const max = 500
	if len(s) > max {
		cut := max
		for cut > 0 && (s[cut]&0xc0) == 0x80 {
			cut--
		}
		s = s[:cut] + "..."
	}
	return s
}

// digits finds the numbers in a line, so lines that differ only in a count,
// a seq or a port are one kind.
var digits = regexp.MustCompile(`[0-9]+`)

// Printf writes one line of the given kind, redacted, unless a line of that
// kind was written in the last minute; the lines held back are counted and
// the next line of the kind says how many.
func (l *errorLog) Printf(kind, format string, a ...any) {
	line := l.Redact(fmt.Sprintf(format, a...))
	now := l.now()
	l.mu.Lock()
	last, seen := l.last[kind]
	if seen && now.Sub(last) < logEvery {
		l.quiet[kind]++
		l.mu.Unlock()
		return
	}
	held := l.quiet[kind]
	l.last[kind], l.quiet[kind] = now, 0
	l.mu.Unlock()
	if held > 0 {
		line += fmt.Sprintf(" (%d more like this in the last minute not shown)", held)
	}
	l.logger.Printf("export: %s", line)
}

// handle is the SDK's error handler (otel.SetErrorHandler): the kind is the
// error's text with its numbers taken out.
func (l *errorLog) handle(err error) {
	if err == nil {
		return
	}
	msg := l.Redact(err.Error())
	l.Printf("sdk:"+kindOf(msg), "OpenTelemetry SDK: %s", msg)
}

func kindOf(msg string) string {
	k := digits.ReplaceAllString(msg, "#")
	if len(k) > 80 {
		k = k[:80]
	}
	return k
}

// sink is the SDK's logger (otel.SetLogger): its errors and warnings go to
// errorLog; its debug messages (verbosity above 0) are dropped.
type sink struct {
	l     *errorLog
	names string
}

func (s sink) Init(logr.RuntimeInfo)  {}
func (s sink) Enabled(level int) bool { return level <= 0 }
func (s sink) Info(level int, msg string, kv ...any) {
	if level > 0 {
		return
	}
	line := msg + kvText(kv)
	s.l.Printf("sdk-info:"+kindOf(msg), "OpenTelemetry SDK: %s", line)
}
func (s sink) Error(err error, msg string, kv ...any) {
	line := msg + kvText(kv)
	if err != nil {
		line += ": " + err.Error()
	}
	s.l.Printf("sdk-error:"+kindOf(msg), "OpenTelemetry SDK: %s", line)
}
func (s sink) WithValues(kv ...any) logr.LogSink { return s }
func (s sink) WithName(name string) logr.LogSink {
	s.names = strings.TrimPrefix(s.names+"/"+name, "/")
	return s
}

func kvText(kv []any) string {
	var b strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		b.WriteString(" ")
		b.WriteString(fmt.Sprintf("%v=%v", kv[i], kv[i+1]))
	}
	return b.String()
}
