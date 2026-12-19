package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Tests of the Docker artefacts (threat model C12): they
// read docker/compose.yaml, docker/compose.ca.yaml, docker/Dockerfile and
// docker/Dockerfile.dockerignore and check the invariants the threat model
// states, so a change to those files that breaks one fails here instead of
// being found by hand. No Docker is run.

// dockerDir is the repository's docker folder.
var dockerDir = filepath.Join("..", "..", "docker")

// composeService is the part of a compose service these tests read.
type composeService struct {
	Image       string   `yaml:"image"`
	User        string   `yaml:"user"`
	ReadOnly    bool     `yaml:"read_only"`
	Tmpfs       []string `yaml:"tmpfs"`
	CapDrop     []string `yaml:"cap_drop"`
	CapAdd      []string `yaml:"cap_add"`
	SecurityOpt []string `yaml:"security_opt"`
	Privileged  bool     `yaml:"privileged"`
	NetworkMode string   `yaml:"network_mode"`
	Pid         string   `yaml:"pid"`
	Ports       []any    `yaml:"ports"`
	Volumes     []any    `yaml:"volumes"`
	Environment any      `yaml:"environment"`
	Healthcheck *struct {
		Test []string `yaml:"test"`
	} `yaml:"healthcheck"`
}

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
	Volumes  map[string]any            `yaml:"volumes"`
}

func readCompose(t *testing.T, name string) composeFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dockerDir, name))
	if err != nil {
		t.Fatal(err)
	}
	var cf composeFile
	if err := yaml.Unmarshal(data, &cf); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return cf
}

// interpolation is a compose variable reference, ${NAME}, ${NAME:-default}
// or ${NAME:?message}, whose text may hold a colon.
var interpolation = regexp.MustCompile(`\$\{[^}]*\}`)

// mount is one short-syntax volume entry: source, target and mode.
type mount struct{ source, target, mode string }

func parseMount(t *testing.T, file string, v any) mount {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s: a volume entry in long syntax (%v); the test reads the short syntax only", file, v)
	}
	// A variable reference becomes one word, so its own colons do not split.
	var vars []string
	flat := interpolation.ReplaceAllStringFunc(s, func(m string) string {
		vars = append(vars, m)
		return "\x00" + strconv.Itoa(len(vars)-1) + "\x00"
	})
	back := func(p string) string {
		return regexp.MustCompile("\x00([0-9]+)\x00").ReplaceAllStringFunc(p, func(m string) string {
			i, _ := strconv.Atoi(strings.Trim(m, "\x00"))
			return vars[i]
		})
	}
	parts := strings.Split(flat, ":")
	switch len(parts) {
	case 2:
		return mount{back(parts[0]), back(parts[1]), "rw"}
	case 3:
		return mount{back(parts[0]), back(parts[1]), parts[2]}
	}
	t.Fatalf("%s: volume entry %q is not source:target[:mode]", file, s)
	return mount{}
}

// TestDockerComposeInvariants: the core service of the shipped compose file
// has a read-only root filesystem, drops every capability, cannot gain
// privileges, runs as a numeric non-root user, publishes its port on the
// host's loopback address only, writes only to the state volume and the
// client folder (and its tmpfs folders), and its healthcheck sends no token.
// The CA overlay (compose.ca.yaml) adds a read-only mount only.
func TestDockerComposeInvariants(t *testing.T) {
	cf := readCompose(t, "compose.yaml")
	if len(cf.Services) != 1 {
		t.Fatalf("compose.yaml has %d services, want the core alone", len(cf.Services))
	}
	core, ok := cf.Services["core"]
	if !ok {
		t.Fatal("compose.yaml has no core service")
	}

	if !core.ReadOnly {
		t.Error("the core's root filesystem is not read_only")
	}
	if !slices.Equal(core.CapDrop, []string{"ALL"}) {
		t.Errorf("cap_drop is %v, want [ALL]", core.CapDrop)
	}
	if len(core.CapAdd) != 0 || core.Privileged {
		t.Errorf("the core adds capabilities %v or is privileged (%t)", core.CapAdd, core.Privileged)
	}
	if !slices.Contains(core.SecurityOpt, "no-new-privileges:true") {
		t.Errorf("security_opt %v lacks no-new-privileges:true", core.SecurityOpt)
	}
	if core.NetworkMode != "" || core.Pid != "" {
		t.Errorf("the core shares the host's network (%q) or process namespace (%q)", core.NetworkMode, core.Pid)
	}

	// A numeric uid and gid, neither of them root.
	uid, gid, ok := strings.Cut(core.User, ":")
	u, uerr := strconv.Atoi(uid)
	g, gerr := strconv.Atoi(gid)
	if !ok || uerr != nil || gerr != nil || u <= 0 || g <= 0 {
		t.Errorf("user %q is not a numeric non-root uid:gid", core.User)
	}

	// Ports: the host's loopback address only, short syntax.
	if len(core.Ports) == 0 {
		t.Error("the core publishes no port")
	}
	for _, p := range core.Ports {
		s, ok := p.(string)
		if !ok || !strings.HasPrefix(s, "127.0.0.1:") || strings.Count(s, ":") != 2 {
			t.Errorf("port %v is not published on 127.0.0.1 only (127.0.0.1:<host>:<container>)", p)
		}
	}

	// Writable mounts: the state volume and the client folder, nothing else.
	writable := map[string]string{}
	for _, v := range core.Volumes {
		m := parseMount(t, "compose.yaml", v)
		switch m.mode {
		case "ro":
		case "rw":
			writable[m.target] = m.source
		default:
			t.Errorf("volume %v has mode %q", v, m.mode)
		}
	}
	if len(writable) != 2 || writable["/var/lib/tg"] != "tg-state" || !strings.HasPrefix(writable["/tg-client"], "${TG_CLIENT_DIR") {
		t.Errorf("writable mounts %v; want only tg-state at /var/lib/tg and ${TG_CLIENT_DIR} at /tg-client", writable)
	}
	if _, ok := cf.Volumes["tg-state"]; !ok {
		t.Error("tg-state is not a named volume of the compose file")
	}
	for _, tm := range core.Tmpfs {
		path, _, _ := strings.Cut(tm, ":")
		if path != "/tmp" && path != "/home/tg" {
			t.Errorf("tmpfs %q: only /tmp and /home/tg are expected", tm)
		}
	}
	if core.Environment != nil {
		t.Errorf("the core service sets environment variables %v; the image and config.yaml carry its settings", core.Environment)
	}

	// The healthcheck: a TLS handshake that trusts core.crt and sends no token.
	if core.Healthcheck == nil || len(core.Healthcheck.Test) == 0 {
		t.Fatal("the core has no healthcheck")
	}
	hc := strings.Join(core.Healthcheck.Test, " ")
	for _, bad := range []string{"core.token", "Authorization", "Bearer", "tg_sess_", "tg_code_", "tg_scope_", "TG_TOKEN", "/health"} {
		if strings.Contains(hc, bad) {
			t.Errorf("the healthcheck mentions %q; it must send no token and call no route", bad)
		}
	}
	if !strings.Contains(hc, "/tg-client/core.crt") || !strings.Contains(hc, `require("tls")`) {
		t.Errorf("the healthcheck is not a TLS handshake that trusts core.crt: %s", hc)
	}

	// The CA overlay adds the CA folder, read-only, and nothing else.
	ca := readCompose(t, "compose.ca.yaml")
	for name, s := range ca.Services {
		if name != "core" {
			t.Errorf("compose.ca.yaml adds service %s", name)
		}
		if s.User != "" || s.ReadOnly || len(s.CapAdd) != 0 || s.Privileged || len(s.Ports) != 0 || len(s.SecurityOpt) != 0 || s.Environment != nil {
			t.Errorf("compose.ca.yaml changes more of the core than a mount: %+v", s)
		}
		for _, v := range s.Volumes {
			if m := parseMount(t, "compose.ca.yaml", v); m.mode != "ro" || m.target != "/run/tg-ca" {
				t.Errorf("compose.ca.yaml mounts %v; want the CA folder read-only at /run/tg-ca", v)
			}
		}
	}
}

// instruction is one Dockerfile instruction with its continuation lines
// joined.
type instruction struct {
	line int
	cmd  string // upper case
	rest string
}

func readDockerfile(t *testing.T) []instruction {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dockerDir, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	var out []instruction
	var cur strings.Builder
	start := 0
	for i, raw := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if cur.Len() == 0 && (line == "" || strings.HasPrefix(line, "#")) {
			continue
		}
		if cur.Len() == 0 {
			start = i + 1
		}
		cont := strings.HasSuffix(line, `\`)
		cur.WriteString(strings.TrimSuffix(line, `\`))
		cur.WriteString(" ")
		if cont {
			continue
		}
		text := strings.TrimSpace(cur.String())
		cur.Reset()
		word, rest, _ := strings.Cut(text, " ")
		out = append(out, instruction{line: start, cmd: strings.ToUpper(word), rest: strings.TrimSpace(rest)})
	}
	if cur.Len() != 0 {
		t.Fatal("the Dockerfile ends in a continuation line")
	}
	return out
}

var (
	digestPinned = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(:[A-Za-z0-9._-]+)?@sha256:[0-9a-f]{64}$`)
	argRef       = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$|^\$([A-Za-z_][A-Za-z0-9_]*)$`)
)

// fields splits an instruction's text into its words, the leading --options
// apart.
func fields(rest string) (opts map[string]string, words []string) {
	opts = map[string]string{}
	for _, w := range strings.Fields(rest) {
		if strings.HasPrefix(w, "--") && len(words) == 0 {
			k, v, _ := strings.Cut(strings.TrimPrefix(w, "--"), "=")
			opts[k] = v
			continue
		}
		words = append(words, w)
	}
	return opts, words
}

// TestDockerfileInvariants: every FROM resolves, through its ARG default,
// to an image pinned by sha256 digest, or names an earlier stage; a file
// fetched with ADD carries a sha256 checksum; the build machine's CA reaches
// the build only as a BuildKit secret mount (never COPY, ADD, ENV or ARG);
// a COPY --from names an earlier stage, never a named build context; the
// image runs as a numeric non-root user.
func TestDockerfileInvariants(t *testing.T) {
	ins := readDockerfile(t)
	args := map[string]string{} // global ARG defaults, before the first FROM
	stageArgs := map[string]string{}
	stages := map[string]bool{}
	froms := 0
	finalUser := ""
	for _, in := range ins {
		switch in.cmd {
		case "ARG":
			name, def, _ := strings.Cut(in.rest, "=")
			if froms == 0 {
				args[name] = def
			} else {
				stageArgs[name] = def
			}
		case "FROM":
			froms++
			stageArgs = map[string]string{}
			finalUser = ""
			_, words := fields(in.rest)
			if len(words) != 1 && !(len(words) == 3 && strings.EqualFold(words[1], "AS")) {
				t.Errorf("line %d: FROM %q is not FROM <image> [AS <name>]", in.line, in.rest)
				continue
			}
			image := words[0]
			if m := argRef.FindStringSubmatch(image); m != nil {
				name := m[1] + m[2]
				def, ok := args[name]
				if !ok {
					t.Errorf("line %d: FROM %s names ARG %s, which has no default before the first FROM", in.line, image, name)
					continue
				}
				image = def
			}
			if !stages[image] && !digestPinned.MatchString(image) {
				t.Errorf("line %d: FROM %q is neither an earlier stage nor an image pinned by sha256 digest", in.line, image)
			}
			if len(words) == 3 {
				stages[words[2]] = true
			}
		case "ADD":
			opts, words := fields(in.rest)
			for _, src := range words[:len(words)-1] {
				if strings.Contains(src, "://") && !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(opts["checksum"]) {
					t.Errorf("line %d: ADD of %s without a sha256 checksum", in.line, src)
				}
			}
		case "USER":
			u := in.rest
			for name, def := range stageArgs {
				u = strings.ReplaceAll(u, "${"+name+"}", def)
			}
			finalUser = u
		}

		// The build CA: only ever a secret mount on RUN.
		lower := strings.ToLower(in.rest)
		mentionsCA := strings.Contains(lower, "build_ca") || strings.Contains(lower, "build-ca")
		switch in.cmd {
		case "COPY", "ADD", "ENV", "ARG", "LABEL", "VOLUME", "ONBUILD":
			if mentionsCA {
				t.Errorf("line %d: %s names the build CA; it may reach the build only as a BuildKit secret", in.line, in.cmd)
			}
		case "RUN":
			if mentionsCA && !strings.Contains(in.rest, "--mount=type=secret,id=build_ca,") {
				t.Errorf("line %d: RUN names the build CA without mounting it as a BuildKit secret", in.line)
			}
			for _, m := range regexp.MustCompile(`--mount=(\S+)`).FindAllStringSubmatch(in.rest, -1) {
				if !strings.HasPrefix(m[1], "type=secret,") {
					t.Errorf("line %d: RUN mounts %s; only BuildKit secrets are expected", in.line, m[1])
				}
			}
		}
		for _, mn := range regexp.MustCompile(`--mount=type=secret,(\S+)`).FindAllStringSubmatch(in.rest, -1) {
			if !strings.Contains(mn[1], "id=build_ca") || !strings.Contains(mn[1], "target=/run/build-ca/") {
				t.Errorf("line %d: a secret mount %s that is not the build CA at /run/build-ca", in.line, mn[1])
			}
		}

		// COPY --from names an earlier stage, never a named build context.
		if in.cmd == "COPY" {
			opts, _ := fields(in.rest)
			if from := opts["from"]; from != "" && !stages[from] {
				t.Errorf("line %d: COPY --from=%s is not an earlier stage", in.line, from)
			}
		}
	}
	if froms == 0 {
		t.Fatal("the Dockerfile has no FROM")
	}
	uid, gid, ok := strings.Cut(finalUser, ":")
	u, uerr := strconv.Atoi(uid)
	g, gerr := strconv.Atoi(gid)
	if !ok || uerr != nil || gerr != nil || u <= 0 || g <= 0 {
		t.Errorf("the image's USER %q is not a numeric non-root uid:gid", finalUser)
	}
}

// ignoreRule is one line of a .dockerignore file.
type ignoreRule struct {
	re      *regexp.Regexp
	negate  bool
	pattern string
}

// ignoreRules reads a .dockerignore file as Docker does: a pattern is
// matched against the path relative to the context root and against each of
// its parent folders (so a matched folder excludes what is beneath it), `*`
// and `?` stay within one path element, `**` spans any number, and the last
// pattern that matches decides.
func ignoreRules(t *testing.T, file string) []ignoreRule {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []ignoreRule
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := ignoreRule{pattern: line}
		if strings.HasPrefix(line, "!") {
			r.negate, line = true, line[1:]
		}
		line = strings.Trim(filepath.ToSlash(filepath.Clean(line)), "/")
		var re strings.Builder
		re.WriteString("^")
		for i := 0; i < len(line); i++ {
			switch c := line[i]; {
			case strings.HasPrefix(line[i:], "**/"):
				re.WriteString("(.*/)?")
				i += 2
			case strings.HasPrefix(line[i:], "**"):
				re.WriteString(".*")
				i++
			case c == '*':
				re.WriteString("[^/]*")
			case c == '?':
				re.WriteString("[^/]")
			default:
				re.WriteString(regexp.QuoteMeta(string(c)))
			}
		}
		re.WriteString("$")
		r.re = regexp.MustCompile(re.String())
		out = append(out, r)
	}
	return out
}

// lastMatch is the index of the last rule matching rel or one of its parent
// folders, or -1.
func lastMatch(rules []ignoreRule, rel string) int {
	last := -1
	for i, r := range rules {
		p := rel
		for {
			if r.re.MatchString(p) {
				last = i
				break
			}
			j := strings.LastIndex(p, "/")
			if j < 0 {
				break
			}
			p = p[:j]
		}
	}
	return last
}

func ignored(rules []ignoreRule, rel string) bool {
	i := lastMatch(rules, rel)
	return i >= 0 && !rules[i].negate
}

// unsafeInImage says why a file must never reach the image build, or "".
func unsafeInImage(rel string) string {
	parts := strings.Split(rel, "/")
	base := parts[len(parts)-1]
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env."):
		return "an env file"
	case base == "config.yaml":
		return "a config.yaml"
	case base == ".npmrc":
		return "a registry setting (.npmrc)"
	}
	for _, p := range parts[:len(parts)-1] {
		if p == "secrets" {
			return "inside a secrets folder"
		}
	}
	return ""
}

// TestDockerBuildContext: the dockerignore is an allow list (everything left
// out, then only what the Dockerfile copies let back in) that keeps env
// files, config.yaml.npmrc and secrets folders out everywhere; and of the files in this working tree that a COPY
// from the build context would bring in, none is an env file, a
// config.yaml, an .npmrc or in a secrets folder. A stray file of that kind
// in a copied folder fails this test before it can reach an image.
func TestDockerBuildContext(t *testing.T) {
	root := filepath.Join("..", "..")
	rules := ignoreRules(t, filepath.Join(dockerDir, "Dockerfile.dockerignore"))
	if len(rules) == 0 || rules[0].pattern != "*" {
		t.Fatal("the dockerignore does not start by leaving everything out (*)")
	}
	for _, p := range []string{"**/.env", "**/.env.*", "**/config.yaml", "**/.npmrc", "**/secrets/", "ui/.npmrc", "ui/node_modules/"} {
		if !slices.ContainsFunc(rules, func(r ignoreRule) bool { return !r.negate && r.pattern == p }) {
			t.Errorf("the dockerignore does not leave out %s", p)
		}
	}
	// The matcher itself, on paths whose fate the file decides.
	for rel, want := range map[string]bool{
		"go.mod": false, "README.md": true, "docs/guide.md": true, "internal/core/core.go": false, "ui/.npmrc": true,
		"ui/node_modules/x/index.js": true, "internal/core/.env": true, "packs/glab/.env.local": true, "docker/compose.yaml": true,
		"docker/entrypoint.sh": false, "examples/config.yaml": true, ".tools/glab/glab.exe": true,
		"internal/core/testdata/config.yaml": true, "packs/glab/config.yaml": true, "cmd/tg/.npmrc": true, "ui/src/.npmrc": true,
		"internal/secrets/token.txt": true, "ui/secrets/a/b.json": true, "packs/glab/pack.yaml": false, "ui/package.json": false,
		"internal/credential/volume.go": false,
	} {
		if got := ignored(rules, rel); got != want {
			t.Errorf("dockerignore on %s: left out %t, want %t", rel, got, want)
		}
	}

	// The sources of every COPY from the build context (no --from).
	var sources []string
	for _, in := range readDockerfile(t) {
		if in.cmd != "COPY" && in.cmd != "ADD" {
			continue
		}
		opts, words := fields(in.rest)
		if _, ok := opts["from"]; ok {
			continue
		}
		for _, src := range words[:len(words)-1] {
			if strings.Contains(src, "://") {
				continue // checked by TestDockerfileInvariants
			}
			if strings.ContainsAny(src, "*?[$") {
				t.Errorf("line %d: COPY source %s is a pattern or variable; name the files", in.line, src)
				continue
			}
			sources = append(sources, strings.Trim(src, "/"))
		}
	}
	if len(sources) == 0 {
		t.Fatal("no COPY from the build context")
	}
	checked := 0
	for _, src := range sources {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(src)), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				// Skip a folder that is left out when no later rule could let
				// anything beneath it back in (ui/node_modules).
				if i := lastMatch(rules, rel); i >= 0 && !rules[i].negate &&
					!slices.ContainsFunc(rules[i+1:], func(r ignoreRule) bool { return r.negate }) {
					return filepath.SkipDir
				}
				return nil
			}
			if ignored(rules, rel) {
				return nil
			}
			checked++
			if why := unsafeInImage(rel); why != "" {
				t.Errorf("%s is %s and would be copied into the image build (COPY %s)", rel, why, src)
			}
			return nil
		})
		if err != nil {
			t.Errorf("COPY source %s: %v", src, err)
		}
	}
	if checked == 0 {
		t.Fatal("no file of the build context was checked")
	}
}
