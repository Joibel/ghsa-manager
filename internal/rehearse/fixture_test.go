package rehearse

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// upstream is the fixture's upstream repository name.
const upstream = "example/upstream"

// fixture is a set of local repositories standing in for GitHub: an upstream
// with main and release-4.0 branches, and advisory forks whose fix PRs are
// refs/pull/<n>/head.
type fixture struct {
	t    *testing.T
	root string
}

// newFixture builds the upstream under t.TempDir(). Every git command it runs is
// isolated from the user's git config and keys, and commits with a fixed author.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, root: t.TempDir()}
	dir := f.url(upstream)
	f.git("", "init", "-q", "-b", "main", dir)
	f.commitFiles(dir, map[string]string{
		"a.go": "package a\n\nconst A = 1\n",
		"b.go": "package a\n\nconst B = 1\n",
	})
	f.git(dir, "branch", "release-4.0")
	return f
}

// url maps a repository name to its local path.
func (f *fixture) url(repo string) string {
	return filepath.Join(f.root, strings.ReplaceAll(repo, "/", "_"))
}

// commit writes files on a branch of repo and commits them, returning the SHA.
func (f *fixture) commit(repo, branch string, files map[string]string) string {
	f.t.Helper()
	dir := f.url(repo)
	f.git(dir, "checkout", "-q", branch)
	return f.commitFiles(dir, files)
}

// forkPR makes a commit on top of base's current upstream head in the fork repo
// and points refs/pull/<pr>/head at it, returning the SHA.
func (f *fixture) forkPR(fork string, pr int, base string, files map[string]string) string {
	f.t.Helper()
	dir := f.url(fork)
	if _, err := os.Stat(dir); err != nil {
		f.git("", "init", "-q", "-b", "main", dir)
	}
	f.git(dir, "fetch", "-q", f.url(upstream), "refs/heads/"+base)
	f.git(dir, "checkout", "-q", "--detach", "FETCH_HEAD")
	sha := f.commitFiles(dir, files)
	f.git(dir, "update-ref", "refs/pull/"+strconv.Itoa(pr)+"/head", sha)
	return sha
}

func (f *fixture) commitFiles(dir string, files map[string]string) string {
	f.t.Helper()
	for name, body := range files {
		path := filepath.Join(dir, name)
		require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(f.t, os.WriteFile(path, []byte(body), 0o600))
	}
	f.git(dir, "add", "-A")
	f.git(dir, "commit", "-q", "-m", "change")
	return f.git(dir, "rev-parse", "HEAD")
}

// git runs git in dir (the current directory when empty) and returns its
// trimmed stdout.
func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	return fixtureGit(f.t, dir, args...)
}

// fixtureGit runs git with the user's config, hooks and signing kept out, and
// a fixed author and committer.
func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := []string{"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}
	if dir != "" {
		full = append([]string{"-C", dir}, full...)
	}
	cmd := exec.CommandContext(t.Context(), "git", append(full, args...)...) //nolint:gosec // test fixture git
	cmd.Env = gitEnv(
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@localhost.invalid",
		"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@localhost.invalid",
		"GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
	)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "git %v: %s", args, stderr.String())
	return strings.TrimSpace(string(out))
}
