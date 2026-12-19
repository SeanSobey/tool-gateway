package grammar

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var segmentRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

var (
	// A Salesforce username: an email-shaped login, unique across every org.
	// A value not shaped like one (example-dev-org) is refused. An alias
	// shaped like one passes: the grammar cannot tell them apart, and sf
	// looks a value up as an alias first (architecture.md section 9; an
	// accepted limit of local mode, threat model A4).
	sfUsernameRe = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9._+-]*@[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)+$`)
	sfIDRe       = regexp.MustCompile(`^[A-Za-z0-9]{15}(?:[A-Za-z0-9]{3})?$`)
	sfSObjectRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,79}$`)
	sfAPIRe      = regexp.MustCompile(`^[1-9][0-9]{1,2}\.0$`)
	// An Atlassian site: a host name in lower case, with no scheme, port or
	// path.
	siteLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	jiraIssueRe = regexp.MustCompile(`^(?:[A-Z][A-Z0-9_]{0,99}-[1-9][0-9]{0,17}|[1-9][0-9]{0,17})$`)
	// A Jira issue key and nothing else (D153, for the writes): the project
	// key (jira-project), a dash, and the issue's number in the project.
	// Jira numbers the issues of a project from 1 and writes the number
	// without leading zeros, so the number is 1 to 10 ASCII digits with no
	// leading zero (PROJ-0, PROJ-01 and PROJ-12345678901 are refused). An
	// issue number alone (10001), which says no project, an ARI and a URL
	// are refused, so the project the whitelist sees is always the key's.
	jiraIssueKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}-[1-9][0-9]{0,9}$`)
	// A Jira project key: exactly the project part of a jira-issue key, so
	// a --project flag and an issue key name a project the same way (D56).
	jiraProjectRe    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}$`)
	confluenceIDRe   = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
	confluenceSpace  = regexp.MustCompile(`^~?[A-Za-z0-9_][A-Za-z0-9_:-]{0,254}$`)
	maxSFUsername    = 80
	maxAtlassianSite = 253

	// A Grafana uid (a datasource's): letters, digits, _
	// and -, 40 characters at most (Grafana's own limit), not starting
	// with a dash; never a name, a URL or a numeric id path.
	grafanaUIDRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,39}$`)
	// A Rundeck project name: Rundeck's own pattern ([-_a-zA-Z0-9+][-._a-zA-Z0-9+]*)
	// without a leading dash or dot, 100 characters at most.
	rundeckProjectRe = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9_.+-]{0,99}$`)
	// A GUID in its canonical lower-case form (a Microsoft 365 group, so a
	// team, id): one spelling per id, so a whitelist entry and a request
	// always compare equal or differ.
	guidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// A Teams channel id (19:<id>@thread.tacv2, or thread.skype for older
	// channels): never a name or a link.
	teamsChannelRe = regexp.MustCompile(`^19:[A-Za-z0-9_-]{1,200}@thread\.(?:tacv2|skype)$`)

	// SQL packs (following D97). A database name: letters, digits, _. and
	// -, not starting with . or -; 128 characters at most for SQL Server,
	// 63 for PostgreSQL (its identifier limit). For example ops-work. No
	// =,:, /, space or quote, so libpq never reads the value as a
	// connection string or URI, and sqlcmd never as anything but a name.
	mssqlDatabaseRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	pgDatabaseRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`)

	// The consul pack (D133). A Consul datacenter: Consul's own rule for the
	// name (lower-case letters, digits, _ and -; agent/config/builder.go,
	// reBasicName, v2.1.1) without a leading dash, 64 characters at most,
	// so a whitelist entry and a request compare as Consul does.
	consulDatacenterRe = regexp.MustCompile(`^[a-z0-9_][a-z0-9_-]{0,63}$`)
	// A Consul node or service name (or a node id, a UUID): letters,
	// digits, _. and -, not starting with . or -, 128 characters at most.
	// consul puts -node and -service into the request's URL path
	// (/v1/catalog/node/<node>), so no slash, percent sign, question mark or
	// anything else that could reach another endpoint.
	consulNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// formatCheckers holds one check per name in pack.Formats. Every format
// refuses a URL, an ARI or anything else that could name another host, so a
// value can only mean what the whitelist sees.
var formatCheckers = map[string]func(string) bool{
	"project-path":   func(v string) bool { return isPath(v, 2) },
	"group-path":     func(v string) bool { return isPath(v, 1) },
	"sf-username":    func(v string) bool { return len(v) <= maxSFUsername && sfUsernameRe.MatchString(v) },
	"sf-id":          sfIDRe.MatchString,
	"sf-sobject":     sfSObjectRe.MatchString,
	"sf-api-version": sfAPIRe.MatchString,
	"atlassian-site": isSite,
	"jira-issue":     jiraIssueRe.MatchString,
	"jira-issue-key": jiraIssueKeyRe.MatchString,
	"jira-project":   jiraProjectRe.MatchString,
	"confluence-id":  confluenceIDRe.MatchString,
	"confluence-space": func(v string) bool {
		return confluenceSpace.MatchString(v)
	},
	"grafana-uid":      grafanaUIDRe.MatchString,
	"rundeck-project":  rundeckProjectRe.MatchString,
	"guid":             guidRe.MatchString,
	"teams-channel-id": teamsChannelRe.MatchString,
	// SQL packs: a database server's host name, in lower case, as the
	// whitelist and the connection's host hold it: no port, instance,
	// comma, path, backslash, scheme or user name, so sqlcmd's
	// tcp:host\instance,port forms and psql's host lists and socket
	// folders are refused.
	"hostname":       isSite,
	"mssql-database": mssqlDatabaseRe.MatchString,
	"pg-database":    pgDatabaseRe.MatchString,
	// D138, for a backend template's values: a git ref (branch, tag or
	// commit) and a path inside a repository. Both are percent-encoded
	// once into the endpoint; these checks keep out what reads as a path
	// step or as glab api's own syntax even before that.
	"git-ref":   isGitRef,
	"repo-path": isRepoPath,
	// The consul pack: a datacenter (a target) and a node or service name
	// (a value consul puts into a URL path).
	"consul-datacenter": consulDatacenterRe.MatchString,
	"consul-name":       consulNameRe.MatchString,
	// Writes (D146, D149): a project path a write may name, a GitLab label
	// and a GitLab username.
	"project-path-write": isWriteProjectPath,
	"gitlab-label":       isGitLabLabel,
	"gitlab-username":    isGitLabUsername,
	// glab mr view's argument: a merge request's iid or a branch name, never
	// a URL or a path glab reads as one (it would name another project or
	// host).
	"mr-ref": isMRRef,
}

// isWriteProjectPath reports whether v is a project-path whose first
// segment holds no dot. glab reads a path of three or more segments whose
// first segment is gitlab.com, its GITLAB_HOST or a dotted host it is signed
// in to as naming that host, so a write's project path never names a host:
// a GitLab group whose name holds a dot cannot be written to.
func isWriteProjectPath(v string) bool {
	first, _, _ := strings.Cut(v, "/")
	return isPath(v, 2) && !strings.Contains(first, ".")
}

// maxGitLabName is the longest label or username accepted, in characters
// (D149; GitLab's namespace paths are at most 255).
const maxGitLabName = 255

// isGitLabLabel reports whether v is a GitLab label's title as glab takes
// it in a repeatable --label: 1 to 255 characters, with no "," (pflag reads
// a string slice's value as comma-separated values, so a comma would make
// two labels) and no '"' (the same reader's quoting). Control and
// bidirectional formatting characters are refused before any format is
// checked; spaces and other scripts are accepted.
func isGitLabLabel(v string) bool {
	n := utf8.RuneCountInString(v)
	return n >= 1 && n <= maxGitLabName && !strings.ContainsAny(v, `,"`)
}

// gitlabUsernameRe is a GitLab username, from GitLab's namespace path rule
// (lib/gitlab/path_regex.rb: letters, digits, "_", "-" and "."), without a
// leading "-" or "." (and so never "@" or a flag), at most 255 characters.
var gitlabUsernameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

// isGitLabUsername reports whether v is a GitLab username, as glab's
// --assignee and --reviewer take one: gitlabUsernameRe, not ending in "."
// and not ending in ".git" or ".atom" (case aside), which GitLab's path
// rule refuses. No ",", so pflag's comma-separated reading of a slice
// always gives one name.
func isGitLabUsername(v string) bool {
	if !gitlabUsernameRe.MatchString(v) || strings.HasSuffix(v, ".") {
		return false
	}
	l := strings.ToLower(v)
	return !strings.HasSuffix(l, ".git") && !strings.HasSuffix(l, ".atom")
}

// D138 bounds: maxRepoPath is in bytes of UTF-8, so an encoded path is at
// most three times that.
const (
	maxGitRef   = 255
	maxRepoPath = 1024
)

var gitRefRe = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9._/+-]*$`)

// isGitRef reports whether v is a git ref as a GitLab API's ref parameter
// takes it: a branch, tag or commit name of letters, digits, ".", "_", "+",
// "-" and "/", at most 255 characters, following git check-ref-format's
// rules for those characters: no leading "-", "/" or "." (so never a flag,
// an absolute path or a dot name), no "..", no "//", no trailing "/" or
// ".", no component starting with "." or ending with ".lock". Every other
// character (":", so never glab api's:branch or a URL; "%", "?", "#", "&",
// "\", "@", spaces) is refused.
func isGitRef(v string) bool {
	if len(v) > maxGitRef || !gitRefRe.MatchString(v) || strings.Contains(v, "..") || strings.Contains(v, "//") ||
		strings.HasSuffix(v, "/") || strings.HasSuffix(v, ".") {
		return false
	}
	for _, c := range strings.Split(v, "/") {
		if strings.HasPrefix(c, ".") || strings.HasSuffix(c, ".lock") {
			return false
		}
	}
	return true
}

// repoPathLookAlikes are characters that read as a slash, a backslash or a
// dot (D138): a path holding one would show as another path than
// the one it names.
var repoPathLookAlikes = []rune{
	0x2215, 0x2044, 0xFF0F, 0x29F8, 0x2571, // division, fraction, full-width and big solidus; box diagonal
	0xFF3C, 0x29F5, 0x29F9, 0xFE68, // full-width, reverse-solidus operator, big and small reverse solidus
	0x2024, 0x2025, 0xFF0E, 0x3002, 0xFE52, 0xFF61, // one and two dot leaders; full-width, ideographic, small and half-width full stops
}

// isRepoPath reports whether v is a path inside a repository: segments
// separated by single "/" (no leading or trailing "/", no empty segment),
// none "." or "..", not starting with "-", at most 1024 bytes in UTF-8 (so
// at most 3072 once percent-encoded), with no "%", "?", "#", "&", ":" or
// "\" (so no encoded separator, query, glab api placeholder, URL or
// Windows path), no Unicode format character (category Cf: zero-width
// spaces and joiners, U+00AD, U+2060, U+FEFF and the bidirectional
// controls) and no character that reads as a slash, a backslash or a dot
// (repoPathLookAlikes). Any other character a file name may hold is
// accepted (spaces, other scripts); control characters are refused before
// any format is checked.
func isRepoPath(v string) bool {
	if v == "" || len(v) > maxRepoPath || strings.HasPrefix(v, "-") || strings.ContainsAny(v, `%?#&:\`) {
		return false
	}
	for _, r := range v {
		if unicode.Is(unicode.Cf, r) || slices.Contains(repoPathLookAlikes, r) {
			return false
		}
	}
	for _, s := range strings.Split(v, "/") {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	return true
}

// isSite reports whether v is a lower-case host name: one or more labels of
// letters, digits and inner dashes, separated by single dots. It is the
// check of both atlassian-site and hostname.
func isSite(v string) bool {
	if v == "" || len(v) > maxAtlassianSite {
		return false
	}
	for _, l := range strings.Split(v, ".") {
		if !siteLabelRe.MatchString(l) {
			return false
		}
	}
	return true
}

// HasFormat reports whether name is a format this package can check.
func HasFormat(name string) bool {
	_, ok := formatCheckers[name]
	return ok
}

// CheckFormat reports whether v passes the named format. An unknown format
// fails.
func CheckFormat(name, v string) bool {
	check, ok := formatCheckers[name]
	return ok && check(v)
}

// IsDate reports whether v is accepted by the date type.
func IsDate(v string) bool { return isDate(v) }

// isPath reports whether v is at least min segments of [A-Za-z0-9_.-]
// separated by single slashes, with no segment equal to "." or "..", and no
// segment starting with a dash. A scheme, whitespace, a backslash, a leading
// or trailing slash and an empty segment all fail.
func isPath(v string, min int) bool {
	segs := strings.Split(v, "/")
	if len(segs) < min {
		return false
	}
	for _, s := range segs {
		if !segmentRe.MatchString(s) || s == "." || s == ".." || strings.HasPrefix(s, "-") {
			return false
		}
	}
	return true
}

// isDate reports whether v is a date (YYYY-MM-DD) or a full ISO 8601
// timestamp with a time zone (RFC 3339, for example 2025-01-28T10:00:00Z).
func isDate(v string) bool {
	if dateRe.MatchString(v) {
		_, err := time.Parse("2006-01-02", v)
		return err == nil
	}
	if len(v) < len("2006-01-02T15:04:05Z") || v[10] != 'T' {
		return false
	}
	_, err := time.Parse(time.RFC3339, v)
	return err == nil
}

// mr-ref (glab mr view's argument). glab v1.115.0 reads the argument first
// as a merge request URL (mrutils.go, resolveMRTarget; cmdutils
// url_parser.go), with or without a scheme (//host/group/project/-/
// merge_requests/1), and the URL's project replaces --repo and its host gets
// its own client; then as a number (strconv.Atoi after one "!" is trimmed,
// so a sign is read too, and 0 is an error); else as a branch, where
// OWNER:branch names a fork's owner. So the value is checked here, not only
// --repo.
var (
	// What glab reads as a number: one optional "!", an optional sign and
	// digits.
	mrNumberLikeRe = regexp.MustCompile(`^!?[+-]?[0-9]+$`)
	// A merge request's iid: 1 to 10 digits with no leading zero (so one
	// spelling per iid, and never 0), after an optional "!".
	mrIIDRe = regexp.MustCompile(`^!?[1-9][0-9]{0,9}$`)
)

// isMRRef reports whether v is a merge request's iid (mrIIDRe) or a branch
// name glab cannot read as anything else. A value glab would read as a
// number must be an iid. A branch must pass git-ref and hold no "://", no
// ":" (a URL's scheme or port, or OWNER:branch), no "@" and no whitespace,
// not start with "/" (a URL path, or // and a host), and, if it holds a
// "/", have no "." in its first segment, so it never reads as a host
// followed by a path (gitlab.example.test/group/project/-/merge_requests/1),
// as project-path-write's first segment never does. git-ref refuses most of
// these already; they are named here too so the rule does not depend on it.
func isMRRef(v string) bool {
	if mrNumberLikeRe.MatchString(v) {
		return mrIIDRe.MatchString(v)
	}
	if strings.Contains(v, "://") || strings.HasPrefix(v, "/") || strings.ContainsAny(v, ":@") ||
		strings.IndexFunc(v, unicode.IsSpace) >= 0 {
		return false
	}
	if first, _, found := strings.Cut(v, "/"); found && strings.Contains(first, ".") {
		return false
	}
	return isGitRef(v)
}

// D156: utc-timestamp, a moment in UTC written exactly as
// YYYY-MM-DDTHH:MM:SSZ (2025-02-01T08:00:00Z), the one form glab v1.115.0's
// ci list --updated-after and --updated-before parse (time.Parse with the
// layout 2006-01-02T15:04:05Z) and the form GitLab's API docs give for the
// commit list's since and until. ASCII digits only; no fraction of a
// second, no offset other than Z, no lower-case t or z, no space; the date
// and time must exist (no February 30, no hour 24, no second 60). A
// template may place it, unlike a date-typed value (pack-format.md
// section 14): it never holds a character the encoding would change.
var utcTimestampRe = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)

// isUTCTimestamp reports whether v is a utc-timestamp.
func isUTCTimestamp(v string) bool {
	if !utcTimestampRe.MatchString(v) {
		return false
	}
	_, err := time.Parse("2006-01-02T15:04:05Z", v)
	return err == nil
}

func init() {
	formatCheckers["utc-timestamp"] = isUTCTimestamp
}
