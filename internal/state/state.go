// Package state locates the folder that holds everything tg writes at run
// time, and reads and writes the files in it: the core's state file, the lock
// that serialises starting a core, and the run folders the backends work in.
//
// The folder is %LOCALAPPDATA%\tg on Windows and $XDG_STATE_HOME/tg (falling
// back to ~/.local/state/tg) elsewhere. The TG_HOME environment variable
// overrides both.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// File names inside the state folder.
const (
	StateFile  = "core.json"        // the running core's pid, port and token
	LockFile   = "core.lock"        // held while a client starts a core
	CoreLog    = "core.log"         // the core's own standard output and error
	ExecLog    = "executions.jsonl" // the older execution log; left in place, no longer written
	DBFile     = "tg.db"            // the SQLite database (with tg.db-wal and tg.db-shm beside it)
	ConfigFile = "config.yaml"
	PolicyFile = "policy.yaml" // the older policy file: imported once into the database, then ignored
	WorkDir    = "work"        // the empty folders backends run in
	// ToolsDir is the tool store: tools/<pack>/<version>/<platform>/,
	// one folder per installed backend version, filled only by tg tools sync
	// from the lock file.
	ToolsDir = "tools"
	// SessionsFile is the client's cache of session tokens, one
	// per selection of tenant, profile and client kind, so each tg command
	// does not ask for a new session.
	SessionsFile = "sessions.json"
)

// EnvHome is the variable that overrides the state folder.
const EnvHome = "TG_HOME"

// Dir returns the absolute path of the state folder. It does not create it.
func Dir() (string, error) {
	if v := os.Getenv(EnvHome); v != "" {
		return filepath.Abs(v)
	}
	d, err := defaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(d)
}

// Ensure creates the state folder, readable only by the current user on Unix.
// On Windows the folder inherits the per-user ACL of the profile folder.
func Ensure(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

// CoreState is what a running core records about itself in StateFile.
type CoreState struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Token     string    `json:"token"`
	StartedAt time.Time `json:"started_at"`
	// Exe is the core's executable, and StartID an operating-system value
	// that identifies this run of the process (its creation time). Together
	// they let a client confirm that a pid really is this core before it
	// stops it.
	Exe     string `json:"exe"`
	StartID string `json:"start_id,omitempty"`
	Version string `json:"version"`

	// URL and HTTP are set by the client, never written: for a core it
	// reaches over HTTPS (docker mode), the core's base address and the
	// HTTP client that trusts only that core's certificate.
	URL  string       `json:"-"`
	HTTP *http.Client `json:"-"`
}

// ReadState reads the state file in dir. A missing file gives an error that
// matches os.ErrNotExist.
func ReadState(dir string) (*CoreState, error) {
	data, err := os.ReadFile(filepath.Join(dir, StateFile))
	if err != nil {
		return nil, err
	}
	s := &CoreState{}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", StateFile, err)
	}
	if s.PID <= 0 || s.Port <= 0 || s.Port > 65535 || s.Token == "" {
		return nil, fmt.Errorf("%s is incomplete", StateFile)
	}
	return s, nil
}

// WriteState writes the state file in dir, readable only by the current user
// (mode 0600 on Unix). It writes a temporary file and renames it, so a reader
// never sees half a file.
func WriteState(dir string, s *CoreState) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf("%s.%d.tmp", StateFile, os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err = Rename(tmp, filepath.Join(dir, StateFile)); err != nil {
		_ = RemoveFile(tmp, dir)
	}
	return err
}

// RemoveStateIf removes the state file in dir when it still records the given
// pid and token, so a core never removes the file of a core that replaced it.
func RemoveStateIf(dir string, pid int, token string) error {
	s, err := ReadState(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil && (s.PID != pid || s.Token != token) {
		return nil
	}
	return RemoveFile(filepath.Join(dir, StateFile), dir)
}

// RemoveStale removes the state file in dir unconditionally. Call it only
// after confirming that the core it names is gone or is not a tg core.
func RemoveStale(dir string) error {
	err := RemoveFile(filepath.Join(dir, StateFile), dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Rename renames from to to, trying again a bounded number of times (21
// tries, 10 ms apart): on Windows a reader holding the file open, or a
// virus scanner looking at a new program, can make a rename fail for a
// moment. It never loops without end.
func Rename(from, to string) error {
	var err error
	for i := 0; ; i++ {
		err = os.Rename(from, to)
		if err == nil || i == 20 {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// WriteFileAtomic writes a file in dir, readable only by the current user,
// through a temporary file and a rename, so a reader never sees half a
// file. It tries the rename a few times, as WriteState does. The temporary
// file's name is unique (os.CreateTemp), so two writers of one file in one
// process never share it: the last rename wins.
func WriteFileAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, name+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, 0o600) // CreateTemp makes it 0600 on Linux; this says so everywhere
	}
	if werr != nil {
		_ = RemoveFile(tmp, dir)
		return werr
	}
	err = Rename(tmp, filepath.Join(dir, name))
	if err != nil {
		_ = RemoveFile(tmp, dir)
	}
	return err
}
