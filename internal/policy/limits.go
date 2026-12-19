package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/SeanSobey/tool-gateway/internal/pack"
)

// Limits.
//
// A rule's limits are written as
//
//	{"rate": {"calls": 30, "window_seconds": 60}, "concurrency": 2,
//	 "max_output_bytes": 200000, "timeout_seconds": 30}
//
// every field optional. The pack's own limits (timeout, output size and
// concurrency) are the defaults. Across the pack and every matching allow
// rule in every layer the strictest value wins: the smallest timeout and
// output size apply, and every rule's concurrency and rate limit applies at
// once (so the strictest binds). A rule's rate and concurrency count the
// calls of one person in one tenant that the rule allowed; the counts are
// kept in memory, by rule id, and start again when the core restarts or a
// new policy version gives the rule a new id. A limit whose stored text
// cannot be read denies (fails closed).

// Rate is a number of calls in a sliding window.
type Rate struct {
	Calls         int `json:"calls"`
	WindowSeconds int `json:"window_seconds"`
}

// Limits are a rule's limits.
type Limits struct {
	Rate           *Rate `json:"rate,omitempty"`
	Concurrency    *int  `json:"concurrency,omitempty"`
	MaxOutputBytes *int  `json:"max_output_bytes,omitempty"`
	TimeoutSeconds *int  `json:"timeout_seconds,omitempty"`
}

// Bounds of what a rule may write.
const (
	MaxRateCalls      = 100000
	MaxRateWindow     = 86400
	MaxConcurrency    = 64
	MaxOutputBytesCap = 1 << 30
	MaxTimeoutSeconds = 3600
)

type rawLimits struct {
	Rate *struct {
		Calls         *number `json:"calls"`
		WindowSeconds *number `json:"window_seconds"`
	} `json:"rate"`
	Concurrency    *number `json:"concurrency"`
	MaxOutputBytes *number `json:"max_output_bytes"`
	TimeoutSeconds *number `json:"timeout_seconds"`
}

func bounded(n *number, what string, min, max int) (*int, error) {
	if n == nil {
		return nil, nil
	}
	v, err := strconv.ParseInt(n.String(), 10, 64)
	if err != nil || v < int64(min) || v > int64(max) {
		return nil, fmt.Errorf("%s must be a whole number from %d to %d", what, min, max)
	}
	i := int(v)
	return &i, nil
}

// ValidateLimits checks a rule's limits completely and returns the
// normalised form to store ("{}" for none).
func ValidateLimits(raw json.RawMessage) (json.RawMessage, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		return json.RawMessage("{}"), nil
	}
	var rl rawLimits
	if err := strictDecode(t, &rl); err != nil {
		return nil, fmt.Errorf("limits %v; it takes rate (calls and window_seconds), concurrency, max_output_bytes and timeout_seconds", err)
	}
	l := &Limits{}
	var err error
	if rl.Rate != nil {
		if rl.Rate.Calls == nil || rl.Rate.WindowSeconds == nil {
			return nil, errors.New("limits: rate needs calls and window_seconds")
		}
		calls, err := bounded(rl.Rate.Calls, "limits: rate.calls", 1, MaxRateCalls)
		if err != nil {
			return nil, err
		}
		win, err := bounded(rl.Rate.WindowSeconds, "limits: rate.window_seconds", 1, MaxRateWindow)
		if err != nil {
			return nil, err
		}
		l.Rate = &Rate{Calls: *calls, WindowSeconds: *win}
	}
	if l.Concurrency, err = bounded(rl.Concurrency, "limits: concurrency", 1, MaxConcurrency); err != nil {
		return nil, err
	}
	if l.MaxOutputBytes, err = bounded(rl.MaxOutputBytes, "limits: max_output_bytes", 1, MaxOutputBytesCap); err != nil {
		return nil, err
	}
	if l.TimeoutSeconds, err = bounded(rl.TimeoutSeconds, "limits: timeout_seconds", 1, MaxTimeoutSeconds); err != nil {
		return nil, err
	}
	if *l == (Limits{}) {
		return json.RawMessage("{}"), nil
	}
	return json.Marshal(l)
}

// ParseLimits decodes a rule's stored limits.
func ParseLimits(raw json.RawMessage) (*Limits, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "{}" {
		return &Limits{}, nil
	}
	l := &Limits{}
	dec := json.NewDecoder(bytes.NewReader(t))
	dec.DisallowUnknownFields()
	if err := dec.Decode(l); err != nil {
		return nil, err
	}
	positive := func(p *int) bool { return p == nil || *p >= 1 }
	if !positive(l.Concurrency) || !positive(l.MaxOutputBytes) || !positive(l.TimeoutSeconds) ||
		(l.Rate != nil && (l.Rate.Calls < 1 || l.Rate.WindowSeconds < 1)) {
		return nil, errors.New("a limit is not positive")
	}
	return l, nil
}

// RuleLimits are the limits of one matching allow rule.
type RuleLimits struct {
	RuleID string
	L      *Limits
	Err    error
}

// KeyedRate is a rate limit and the rule it belongs to.
type KeyedRate struct {
	RuleID string `json:"rule_id"`
	Rate
}

// KeyedConcurrency is a concurrency limit and the rule it belongs to.
type KeyedConcurrency struct {
	RuleID string `json:"rule_id"`
	Max    int    `json:"max"`
}

// Effective are the limits one request runs under.
type Effective struct {
	TimeoutSeconds int `json:"timeout_seconds"`
	MaxOutputBytes int `json:"max_output_bytes"`
	// PackConcurrency is the pack's own concurrency limit.
	PackConcurrency int                `json:"pack_concurrency"`
	Concurrency     []KeyedConcurrency `json:"concurrency,omitempty"`
	Rates           []KeyedRate        `json:"rates,omitempty"`
	// Tighter is true when a rule made any limit tighter than the pack's.
	Tighter bool `json:"-"`
}

// EffectiveLimits combines the pack's limits and every matching rule's: the
// strictest wins. A rule whose limits cannot be read is an error (deny).
func EffectiveLimits(p pack.Limits, rules []RuleLimits) (*Effective, error) {
	e := &Effective{TimeoutSeconds: p.TimeoutSeconds, MaxOutputBytes: p.MaxOutputBytes, PackConcurrency: p.Concurrency}
	for _, r := range rules {
		if r.Err != nil {
			return nil, fmt.Errorf("the limits of rule %s cannot be read", r.RuleID)
		}
		l := r.L
		if l.TimeoutSeconds != nil && *l.TimeoutSeconds < e.TimeoutSeconds {
			e.TimeoutSeconds, e.Tighter = *l.TimeoutSeconds, true
		}
		if l.MaxOutputBytes != nil && *l.MaxOutputBytes < e.MaxOutputBytes {
			e.MaxOutputBytes, e.Tighter = *l.MaxOutputBytes, true
		}
		if l.Concurrency != nil {
			e.Concurrency = append(e.Concurrency, KeyedConcurrency{RuleID: r.RuleID, Max: *l.Concurrency})
			if *l.Concurrency < p.Concurrency {
				e.Tighter = true
			}
		}
		if l.Rate != nil {
			e.Rates = append(e.Rates, KeyedRate{RuleID: r.RuleID, Rate: *l.Rate})
			e.Tighter = true
		}
	}
	return e, nil
}

// number is a JSON number exactly as written. A string that looks like a
// number ("30") is refused: limits and bounds are written as numbers.
type number string

func (n *number) UnmarshalJSON(b []byte) error {
	t := bytes.TrimSpace(b)
	if len(t) == 0 || !(t[0] == '-' || (t[0] >= '0' && t[0] <= '9')) {
		return errors.New("must be a number")
	}
	*n = number(t)
	return nil
}

func (n number) String() string { return string(n) }
