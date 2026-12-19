package client

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// hintTimeout bounds each git call.
const hintTimeout = 2 * time.Second

// Hints reads the current folder's git remote (origin) and branch by running
// git with fixed arguments and no shell. If git is missing or the folder is
// not in a repository it returns no hints. The core treats hints as
// untrusted input.
func Hints(ctx context.Context) map[string]string {
	if !inRepository() {
		return nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	var remote, branch string
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if out, ok := git(ctx, "remote", "get-url", "origin"); ok {
			remote, _ = ReduceRemote(out)
		}
	}()
	go func() {
		defer wg.Done()
		if out, ok := git(ctx, "rev-parse", "--abbrev-ref", "HEAD"); ok && out != "HEAD" {
			branch = out
		}
	}()
	wg.Wait()
	hints := map[string]string{}
	if remote != "" {
		hints["git_remote"] = remote
	}
	if branch != "" {
		hints["git_branch"] = branch
	}
	if len(hints) == 0 {
		return nil
	}
	return hints
}

// inRepository reports whether the current folder or a parent holds a .git
// entry, or GIT_DIR is set. Starting git costs a process each time, so the
// client does not run it where it cannot find a repository.
func inRepository() bool {
	if os.Getenv("GIT_DIR") != "" {
		return true
	}
	dir, err := os.Getwd()
	if err != nil {
		return false
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func git(ctx context.Context, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, hintTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	s := strings.TrimSpace(out.String())
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return "", false
	}
	return s, true
}

// ReduceRemote reduces a git remote URL to its project path without ".git":
// https://host/group/project.git, ssh://git@host:2222/group/project.git and
// git@host:group/project.git all give group/project. A local path or
// anything else unrecognised gives false.
func ReduceRemote(remote string) (string, bool) {
	r := strings.TrimSpace(remote)
	if r == "" || strings.Contains(r, `\`) {
		return "", false
	}
	var path string
	if strings.Contains(r, "://") {
		u, err := url.Parse(r)
		if err != nil || u.Host == "" || u.Scheme == "file" {
			return "", false
		}
		path = u.Path
	} else {
		// scp-like: [user@]host:path, with no slash before the colon.
		i := strings.Index(r, ":")
		if i <= 0 || strings.Contains(r[:i], "/") {
			return "", false
		}
		path = r[i+1:]
	}
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	if path == "" || strings.ContainsAny(path, " \t") {
		return "", false
	}
	return path, true
}
