package runner

import "strings"

// BaseEnv is the fixed list of variables a backend receives from the core's
// environment on Windows: what Windows itself needs to start a program, and
// what a tool needs to find the user's profile, application data and temp
// folder. PATH is deliberately absent, so a backend cannot find a pager,
// editor or browser by name.
var BaseEnv = []string{
	"SystemRoot", "SystemDrive", "windir",
	"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "USERNAME",
	"APPDATA", "LOCALAPPDATA",
	"TEMP", "TMP",
}

// envKey gives the key under which a variable name is unique. Windows names
// are case-insensitive.
func envKey(name string) string { return strings.ToUpper(name) }
