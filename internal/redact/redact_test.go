package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestArgs(t *testing.T) {
	tok := "glpat-" + "Ab3dEf6hIj" + "9kLm2nOp5q"
	in := []string{"mr", "list", "--repo", "group/project", "--search", "fix " + tok, "--token", "plain", "--api-key=xyz", "--all", "--label", "bug"}
	out := Args(in)
	joined := strings.Join(out, " ")
	for _, bad := range []string{tok, "plain", "xyz"} {
		if strings.Contains(joined, bad) {
			t.Errorf("%q survived: %q", bad, out)
		}
	}
	for _, keep := range []string{"group/project", "--all", "bug", "--token", "--api-key=" + Mask} {
		if !strings.Contains(joined, keep) {
			t.Errorf("%q was lost: %q", keep, out)
		}
	}
	if len(out) != len(in) {
		t.Errorf("length changed: %q", out)
	}
	if in[5] != "fix "+tok {
		t.Error("the input was changed")
	}
}

// TestArgsSingleDash (D125): in a single-dash grammar's rebuilt list a flag
// is -name, so a value given to -token, -http-auth or -db-pass is masked
// whatever it looks like, in both forms, and ordinary single-dash flags and
// their values are kept.
func TestArgsSingleDash(t *testing.T) {
	in := []string{"catalog", "nodes", "-datacenter", "dc1", "-token", "plain-one", "-http-auth=user:plain-two", "-db-pass", "plain-three",
		"-token=-plain-four", "-stale", "-node-meta", "rack=a", "-author", "jane"}
	out := Args(in)
	joined := strings.Join(out, " ")
	for _, bad := range []string{"plain-one", "plain-two", "plain-three", "plain-four"} {
		if strings.Contains(joined, bad) {
			t.Errorf("%q survived: %q", bad, out)
		}
	}
	want := []string{"catalog", "nodes", "-datacenter", "dc1", "-token", Mask, "-http-auth=" + Mask, "-db-pass", Mask,
		"-token=" + Mask, "-stale", "-node-meta", "rack=a", "-author", "jane"}
	if strings.Join(out, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("Args(%q)\n = %q\nwant %q", in, out, want)
	}
}

func TestValue(t *testing.T) {
	for _, v := range []string{
		"Bearer abcdefghijkl",
		"eyJ" + "hbGciOiJIUzI1NiJ9.eyJ" + "zdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"https://user:pa55word@host.example.test/x",
		"password=hunter2",
		strings.Repeat("a1B2", 12),
	} {
		if got := Value(v); !strings.Contains(got, Mask) {
			t.Errorf("Value(%q) = %q", v, got)
		}
	}
	for _, v := range []string{"group/project", "feature/add-login", "2025-01-28", "json"} {
		if got := Value(v); got != v {
			t.Errorf("Value(%q) = %q", v, got)
		}
	}
}

func TestGatewayTokens(t *testing.T) {
	for _, tok := range []string{"tg_sess_" + strings.Repeat("ab", 32), "tg_scope_" + strings.Repeat("0f", 32), "tg_scope_" + strings.Repeat("1", 16), "tg_code_" + strings.Repeat("c4", 32)} {
		if got := Value("x " + tok + " y"); strings.Contains(got, tok[8:]) {
			t.Errorf("%q survived: %q", tok, got)
		}
		if got := string(JSON(map[string]string{"note": tok})); strings.Contains(got, tok[8:]) {
			t.Errorf("%q survived in JSON: %s", tok, got)
		}
	}
}

// credentialShape is one invented value of a shape a pack's credential can
// take. byShape says the value is recognised wherever it appears; the others
// (passwords, a Rundeck token) have no prefix and are masked only by their
// name or as the password part of a URL.
type credentialShape struct {
	pack, what, value string
	byShape           bool
}

// corpus holds one realistic, invented value per credential shape of each
// pack. None is a real credential.
func corpus(t *testing.T) []credentialShape {
	vendorKey := "API-" + "Q7XK2M9RZP4WB8NT3VJ6HD5LC1Y"
	if len(vendorKey) != 31 {
		t.Fatalf("the vendor key is %d characters, want 31", len(vendorKey))
	}
	encodedKey := base64.StdEncoding.EncodeToString([]byte("Xk3mQ9wBf2Lr7Tz1Pa4N:Gh8sV2kD5nRq0WcY6uJ3eF"))
	return []credentialShape{
		{"glab", "personal access token", "glpat-" + "Xq7RmT2vK9" + "pLw4ZsN8bD", true},
		{"glab", "routable personal access token", "glpat-" + "Q2xvdWRUZXN0VG9rZW5WYWx1ZQ1" + ".01.0w1a2b3c4", true},
		{"gcx", "service-account token", "glsa_" + "Fk3Lm9Qw2Er7Ty5U" + "i8Op1As4Df6Gh0Jk" + "_1a2b3c4d", true},
		{"gcx", "Grafana Cloud token", "glc_" + "eyJ" + "vIjoiMTIzNDU2IiwibiI6InRnLXRlc3QifQ==", true},
		{"twg", "TWG app token (Atlassian API token)", "ATATT3xFfGF0" + strings.Repeat("Tq9vXk2Lr7"+"Wm_Pz4-Nb6", 9) + "=1A2B3C4D", true},
		{"sf", "SFDX auth URL", "force:" + "//PlatformCLI::5Aep" + "861InventedRefreshToken.ForTests0123@org.my.salesforce.example.test", true},
		{"vendor", "API key", vendorKey, true},
		{"search", "API key (encoded)", encodedKey, true},
		{"search", "password", "Wq3Zr8Lm2K" + "x7Vt5Np9Hb", false},
		{"gcx", "password", "Correct-Horse-7-Battery", false},
		{"rd", "API token", "Rk4Tn8Wq2Lp6Zx9V" + "m3Hc7Jb5Fd1Gs0Ya", false},
	}
}

// TestCredentialCorpus: every shape is masked by Value and by Args wherever
// it can be told from ordinary text, and a shape with no prefix wherever its
// name says what it is.
func TestCredentialCorpus(t *testing.T) {
	for _, c := range corpus(t) {
		name := c.pack + " " + c.what
		check := func(where, got string) {
			t.Helper()
			if strings.Contains(got, c.value) || !strings.Contains(got, Mask) {
				t.Errorf("%s %s: %q", name, where, got)
			}
			// No part of twelve characters of the value may survive either
			// (a pattern that stopped early would leave the rest). An auth
			// URL's instance host, after the @, is not secret and is the
			// same as the surrounding text's.
			secret := c.value
			if at := strings.LastIndex(secret, "@"); at > 0 {
				secret = secret[:at]
			}
			for i := 0; i+12 <= len(secret); i += 4 {
				if part := secret[i : i+12]; strings.Contains(got, part) {
					t.Errorf("%s %s: %q survived in %q", name, where, part, got)
					break
				}
			}
		}
		checkArgs := func(where string, args []string) {
			t.Helper()
			check(where, strings.Join(Args(args), " "))
		}
		if c.byShape {
			check("alone", Value(c.value))
			check("in a sentence", Value("the value "+c.value+" was used"))
			checkArgs("as a flag value", []string{"mr", "list", "--search", c.value})
			checkArgs("in --flag=value", []string{"mr", "list", "--search=" + c.value})
			checkArgs("in a URL query", []string{"api", "--url", "https://host.example.test/api/v1/items?q=" + c.value + "&page=2"})
			checkArgs("in a URL path", []string{"api", "https://host.example.test/api/v1/" + c.value + "/items"})
			check("in JSON text", Value(`{"query":{"match":{"message":"`+c.value+`"}}}`))
			check("in a JSON string", string(JSON(map[string]any{"note": "the value " + c.value})))
		}
		// Every shape, with or without a prefix, is masked by its name.
		for _, flag := range []string{"--token", "--password", "--pass", "--pwd", "--passphrase", "--auth", "--basic-auth", "--api-key", "--db-pass"} {
			checkArgs(flag, []string{"query", flag, c.value})
			checkArgs(flag+"=", []string{"query", flag + "=" + c.value})
		}
		check("as a URL's password", Value("https://svc-reader:"+c.value+"@svc.example.test:8443/items"))
		for _, key := range []string{"password", "token", "access_token", "private_token", "apiKey", "client_secret"} {
			check("as "+key+"= in a query", Value("https://host.example.test/x?a=1&"+key+"="+c.value))
			check(`as "`+key+`" in JSON text`, Value(`{"user":"svc-reader","`+key+`": "`+c.value+`"}`))
		}
		check("under a JSON key", string(JSON(map[string]any{"password": c.value})))
	}
}

// TestNearMisses: ordinary text that looks a little like a credential is left
// alone, so redaction does not mask output wholesale.
func TestNearMisses(t *testing.T) {
	word := "internationalisationcommittees"
	if len(word) != 30 {
		t.Fatalf("the word is %d characters", len(word))
	}
	for _, v := range []string{
		word,
		"3f2b8c1e-7d4a-4e9b-b6a2-9c0d1e2f3a4b", // a uuid
		"4f966da",                              // a short commit sha
		"API-docs", "API-V2-ENDPOINT", "API-1234", "see API-GUIDELINES for the rules",
		"glsa_token", "glc_x", "ATATT", "an auth URL starts with force://",
		"0015g00000ABCdeAAH", // a Salesforce record id
		"max_tokens=5", "tokenizer=simple", "keyword=deploy",
		`{"password_policy":"strong","tokens":3}`,
		"https://gitlab.example.test/group/project/-/merge_requests/12",
	} {
		if got := Value(v); got != v {
			t.Errorf("Value(%q) = %q", v, got)
		}
	}
	// A full commit sha is 40 characters and is masked by the long-string
	// rule, as it was before the corpus: kept as it is.
	if got := Value("6f42b88" + strings.Repeat("0a1b2c3d4e", 3) + "abc"); got != Mask {
		t.Errorf("a full commit sha: %q", got)
	}
	in := []string{"mr", "list", "--author", "jane", "--bypass", "cache", "--passthrough", "x", "--key", "PROJ-123",
		"--user", "jane.doe", "--sort", "updated", "--compass", "north", "--oauth-provider", "gitlab"}
	if got := Args(in); strings.Join(got, " ") != strings.Join(in, " ") {
		t.Errorf("Args(%q) = %q", in, got)
	}
}

// TestJSONKeys: an audit image masks the value under every key whose name
// says it is a secret, with the same words as the flags, and leaves keys
// that only contain one of the short words alone.
func TestJSONKeys(t *testing.T) {
	const v = "hunter2x"
	for _, key := range []string{"pwd", "passphrase", "client_secret", "auth", "basic_auth", "cookie", "db-pass", "api-key", "accessToken", "Password"} {
		if got := string(JSON(map[string]any{key: v})); strings.Contains(got, v) || !strings.Contains(got, Mask) {
			t.Errorf("%s: %s", key, got)
		}
	}
	for _, key := range []string{"author", "author_person_id", "bypass", "compass", "oauth_provider"} {
		if got := string(JSON(map[string]any{key: v})); !strings.Contains(got, v) {
			t.Errorf("%s was masked: %s", key, got)
		}
	}
}
