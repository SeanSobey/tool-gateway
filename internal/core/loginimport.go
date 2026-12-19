package core

// The login import (pack-format.md section 2,
// connection.credential.isolated.import): in docker mode a pack whose
// backend keeps a login of its own (sf) gets it once per connection from
// the connection's credential reference. The core runs the pack's own
// program with the import's arguments, in the connection's environment and
// config folder, and writes the secret (sf's SFDX auth URL, which holds a
// refresh token) to its standard input and nowhere else: never an argument,
// a file of the core's, the environment, a log, the database or an answer.
// Later runs use the imported login. The import runs again whenever the
// secret's stamp changes (the reference, a secret set again, the env file
// changed), and a failed import refuses the run with the backend's error
// text redacted.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// importStampFile holds, in the connection's own folder (outside the
// backend's home), the stamp of the secret last imported: a hash of the
// reference's id, provider, locator, variables and rotation time, the env
// file's size and time, and the import's arguments. Never the secret.
const importStampFile = "import.stamp"

// importOutput bounds what an import may print.
const importOutput = 256 * 1024

// importStamp is the stamp of a connection's import secret: it changes when
// the reference, its secret (rotated_at) or its env file changes, or the
// pack's import arguments do. It holds no secret.
func (c *Core) importStamp(ps *packState, conn *storage.Connection, cred *storage.CredentialRef) string {
	parts := []string{conn.ID, ps.pack.ID, strings.Join(ps.pack.Connection.Credential.Isolated.Import.Args, "\x00")}
	if cred != nil {
		parts = append(parts, cred.ID, cred.Provider, cred.Locator, strings.Join(cred.Variables, ","), timeText(cred.RotatedAt))
		if cred.Provider == storage.ProviderEnvFile {
			parts = append(parts, credential.EnvFileStamp(cred.Locator, c.envFileDirs()))
		}
	}
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// importLock is the lock that lets one import of a connection run at a
// time, so concurrent first runs import once: a channel of one, so a caller
// waiting for it can give up when its own context ends.
func (c *Core) importLock(connID string) chan struct{} {
	m, _ := c.imports.LoadOrStore(connID, make(chan struct{}, 1))
	return m.(chan struct{})
}

// secretPieces is what is masked in an import's output: the secret, and
// each part of it of eight or more characters between the punctuation of a
// URL (an auth URL's client id, refresh token and host), so a backend that
// quotes a part of it is masked too.
func secretPieces(secret string) []string {
	out := []string{secret}
	for _, p := range strings.FieldsFunc(secret, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '_' && r != '-'
	}) {
		if len(p) >= 8 {
			out = append(out, p)
		}
	}
	return out
}

// ensureImported runs the pack's login import for a connection unless the
// stamp of what it last imported is the secret's current one. exe is the
// program the run starts (with the pack's entry script before the import's
// arguments when it is the host's program), env the run's environment,
// which never holds the secret. The outcome is logged without the secret;
// an error refuses the run.
func (c *Core) ensureImported(ctx context.Context, ps *packState, conn *storage.Connection, cred *storage.CredentialRef, exe string, env []string, secret string) error {
	p := ps.pack
	imp := p.Connection.Credential.Isolated.Import
	dir, _, _, err := c.connectionDir(conn)
	if err != nil {
		return err
	}
	stamp := c.importStamp(ps, conn, cred)
	// The run that gets here already holds a slot of the pack's concurrency
	// limit (run and runShared take it before runEnv), so an import is
	// counted under it, and a run waiting for another's import holds its
	// own slot while it waits.
	lock := c.importLock(conn.ID)
	select {
	case lock <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("the caller went away while connection %s's login import was running", conn.Name)
	}
	defer func() { <-lock }()
	if data, err := os.ReadFile(filepath.Join(dir, importStampFile)); err == nil && strings.TrimSpace(string(data)) == stamp {
		return nil
	}
	work, err := os.MkdirTemp(c.workDir, "import-")
	if err != nil {
		return fmt.Errorf("creating a working folder for the login import: %v", err)
	}
	defer func() {
		if err := state.RemoveTree(work, c.workDir); err != nil {
			c.logger.Printf("removing %s: %v", work, err)
		}
	}()
	var args []string
	if pv := ps.view(); exe == pv.exe {
		args = append(args, pv.exeArgs...)
	}
	args = append(args, imp.Args...)
	refID := ""
	if cred != nil {
		refID = cred.ID
	}
	res, err := runner.Run(ctx, runner.Spec{Path: exe, Args: args, Env: env, Dir: work, Timeout: imp.Timeout(),
		MaxOutput: importOutput, Stdin: []byte(secret + "\n")})
	masks := secretPieces(secret)
	fail := func(what string) error {
		c.logger.Printf("%s: the login import of connection %s (credential reference %s) %s", p.ID, conn.Name, refID, what)
		return fmt.Errorf("the login import of connection %s %s; check %s in credential reference %s (set it again with tg admin credential set %s %s --reason \"<why>\")",
			conn.Name, what, imp.Secret, refID, refID, imp.Secret)
	}
	switch {
	case err != nil:
		return fail("could not start: " + maskText(err.Error(), masks))
	case res.Canceled:
		return fmt.Errorf("the caller went away during the login import of connection %s", conn.Name)
	case res.TimedOut:
		return fail(fmt.Sprintf("did not finish within %s", imp.Timeout()))
	case res.Overflow:
		return fail("printed more than the gateway reads")
	case res.ExitCode != 0:
		return fail(fmt.Sprintf("failed (exit %d)%s", res.ExitCode, maskedTail(res.Stderr, masks)))
	}
	if err := state.WriteFileAtomic(dir, importStampFile, []byte(stamp+"\n")); err != nil {
		return fmt.Errorf("recording the login import of connection %s: %v", conn.Name, err)
	}
	c.logger.Printf("%s: imported the login of connection %s from credential reference %s (exit 0, %s)", p.ID, conn.Name, refID, res.Duration.Round(time.Millisecond))
	return nil
}
