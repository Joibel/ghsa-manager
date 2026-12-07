// Package rehearse merges fix PRs onto upstream branches in a private local bare
// repository, to find conflicts before a release. Nothing it makes is pushed.
package rehearse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Joibel/ghsa-manager/internal/state"
)

// RepoDir is the rehearsal repository for an upstream:
// <state dir>/rehearsal/<owner>_<repo>.git.
func RepoDir(upstream string) string {
	return filepath.Join(state.Dir(), "rehearsal", strings.ReplaceAll(upstream, "/", "_")+".git")
}

// Repo is the rehearsal's bare repository.
type Repo struct {
	// URL maps "owner/repo" to a fetch URL. Open sets https://github.com/<repo>.git;
	// tests swap in local paths.
	URL func(repo string) string
	Dir string
}

// Open makes dir and any missing parents private (0700) and initialises a bare
// repository there unless one exists.
func Open(ctx context.Context, dir string) (*Repo, error) {
	if err := mkdirPrivate(dir); err != nil {
		return nil, err
	}
	r := &Repo{Dir: dir, URL: func(repo string) string { return "https://github.com/" + repo + ".git" }}
	_, err := os.Stat(filepath.Join(dir, "HEAD"))
	if errors.Is(err, fs.ErrNotExist) {
		_, err = runGit(r.git(ctx, "init", "--bare", "--quiet", "--shared=0600"))
	}
	if err != nil {
		return nil, fmt.Errorf("opening rehearsal repository: %w", err)
	}
	return r, nil
}

// mkdirPrivate creates dir and its missing parents, and sets each of those and
// dir itself to 0700.
func mkdirPrivate(dir string) error {
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) || d == filepath.Dir(d) {
			break
		}
		missing = append(missing, d)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	for _, d := range append(missing, dir) {
		if err := os.Chmod(d, 0o700); err != nil { //nolint:gosec // a private directory needs its execute bit
			return fmt.Errorf("securing %s: %w", d, err)
		}
	}
	return nil
}

// lockPoll is how long Lock waits between tries while another holds the lock.
const lockPoll = 100 * time.Millisecond

// Lock takes an exclusive flock on dir+".lock", waiting for any other holder
// until ctx is done.
func (r *Repo) Lock(ctx context.Context) (func() error, error) {
	path := r.Dir + ".lock"
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // the tool's own lock file
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	fd := int(f.Fd())
	for {
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			return nil, errors.Join(fmt.Errorf("locking %s: %w", path, err), f.Close())
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(fmt.Errorf("waiting for another rehearsal: %w", ctx.Err()), f.Close())
		case <-time.After(lockPoll):
		}
	}
	return func() error {
		// Closing also releases the lock; unlock first so it isn't left to GC.
		return errors.Join(unix.Flock(fd, unix.LOCK_UN), f.Close())
	}, nil
}

// Fetch fetches refspecs from repo ("owner/repo"). No tags come with them: forks
// and upstream can have different tags of the same name.
func (r *Repo) Fetch(ctx context.Context, repo string, refspecs ...string) error {
	args := append([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--end-of-options", r.URL(repo)}, refspecs...)
	if _, err := runGit(r.git(ctx, args...)); err != nil {
		return fmt.Errorf("fetching from %s: %w", repo, err)
	}
	return nil
}

// RevParse resolves ref to an object name.
func (r *Repo) RevParse(ctx context.Context, ref string) (string, error) {
	out, err := runGit(r.git(ctx, "rev-parse", "--verify", "--end-of-options", ref))
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", ref, err)
	}
	return strings.TrimSpace(out), nil
}

// MergeTree is a three-way merge of theirs into ours with no working tree.
// conflicts is nil when it's clean; otherwise it lists the conflicted paths.
func (r *Repo) MergeTree(ctx context.Context, ours, theirs string) (string, []string, error) {
	cmd := r.git(ctx, "merge-tree", "--write-tree", "--name-only", "--no-messages", "--end-of-options", ours, theirs)
	out, err := runGit(cmd)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return strings.TrimSpace(out), nil, nil
	// Exit 1 is a conflict, with the tree and paths on stdout; git also exits 1
	// for a ref it can't resolve, with nothing on stdout.
	case errors.As(err, &exit) && exit.ExitCode() == 1 && out != "":
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		return lines[0], lines[1:], nil
	default:
		return "", nil, fmt.Errorf("merging %s into %s: %w", theirs, ours, err)
	}
}

// CommitTree makes an unsigned commit of tree with the given parents.
func (r *Repo) CommitTree(ctx context.Context, tree string, parents ...string) (string, error) {
	args := make([]string, 0, 5+2*len(parents))
	args = append(args, "commit-tree", "--no-gpg-sign", "-m", "rehearsal")
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	out, err := runGit(r.git(ctx, append(args, tree)...))
	if err != nil {
		return "", fmt.Errorf("committing %s: %w", tree, err)
	}
	return strings.TrimSpace(out), nil
}

// git builds every git command the rehearsal runs. Credentials come only from
// gh's helper, passed here and never written to a config file; the user's own
// git config (signing, URL rewrites, helpers) and hooks are kept out, and git
// never prompts.
func (r *Repo) git(ctx context.Context, args ...string) *exec.Cmd {
	full := make([]string, 0, 14+len(args))
	full = append(full,
		"-C", r.Dir,
		"-c", "credential.helper=",
		"-c", "credential.helper=!gh auth git-credential",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgsign=false",
		"-c", "user.name=ghsa-manager",
		"-c", "user.email=ghsa-manager@localhost.invalid",
	)
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...) //nolint:gosec // git with the tool's own refs, SHAs and GitHub repo names
	// An empty GIT_ASKPASS also stops git falling back to core.askPass or
	// SSH_ASKPASS, which would open a password dialog on a desktop.
	cmd.Env = gitEnv("GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=")
	return cmd
}

// runGit runs cmd and returns its stdout. A failure carries git's stderr; the
// *exec.ExitError stays in the chain.
func runGit(cmd *exec.Cmd) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// gitEnv is the environment with nothing in it that could point git at another
// repository, inject config, hand gh a token other than its stored login, write
// git's traffic out (with its credentials) or skip checking GitHub's
// certificate; the user's global and system git config are replaced by none.
// extra is added last.
func gitEnv(extra ...string) []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+2+len(extra))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if dropEnv(name) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	return append(out, extra...)
}

func dropEnv(name string) bool {
	switch name {
	case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE",
		"GIT_ASKPASS", "SSH_ASKPASS", "GH_TOKEN", "GITHUB_TOKEN",
		"GIT_CURL_VERBOSE", "GIT_SSL_NO_VERIFY":
		return true
	}
	return strings.HasPrefix(name, "GIT_CONFIG") || strings.HasPrefix(name, "GIT_TRACE")
}
