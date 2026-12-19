//go:build unix

package runner

// BaseEnv is the fixed list of variables a backend receives from the core's
// environment on Unix: the user's home and name, the XDG folders where tools
// keep their configuration and caches, the temp folder and the language.
// PATH is deliberately absent, so a backend cannot find a pager, editor or
// browser by name.
var BaseEnv = []string{
	"HOME", "USER", "LOGNAME",
	"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
	"TMPDIR", "LANG",
}

func envKey(name string) string { return name }
