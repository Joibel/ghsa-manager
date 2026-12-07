package rehearse

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fork = "example/upstream-ghsa-xxxx-yyyy-zzzz"

// openFixtureRepo opens a rehearsal repository that fetches from f's local
// repositories.
func openFixtureRepo(t *testing.T, f *fixture) *Repo {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	r, err := Open(t.Context(), RepoDir(upstream))
	require.NoError(t, err)
	r.URL = f.url
	return r
}

func TestRepoDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/x/state")
	assert.Equal(t, "/x/state/ghsa-manager/rehearsal/example_upstream.git", RepoDir("example/upstream"))
}

func TestOpenCreatesPrivateBareRepo(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "state", "rehearsal", "x.git")
	r, err := Open(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, dir, r.Dir)
	assert.Equal(t, "https://github.com/example/upstream.git", r.URL("example/upstream"))

	bare, err := r.git(t.Context(), "rev-parse", "--is-bare-repository").Output()
	require.NoError(t, err)
	assert.Equal(t, "true\n", string(bare))
	for _, d := range []string{filepath.Join(base, "state"), filepath.Join(base, "state", "rehearsal"), dir} {
		info, statErr := os.Stat(d)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), d)
	}

	for _, d := range []string{"objects", "refs"} {
		info, statErr := os.Stat(filepath.Join(dir, d))
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), d)
	}
	for _, name := range []string{"config", "HEAD"} {
		info, statErr := os.Stat(filepath.Join(dir, name))
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), name)
	}

	// A second Open reuses the repository: what was fetched is still there.
	f := newFixture(t)
	r.URL = f.url
	require.NoError(t, r.Fetch(t.Context(), upstream, "refs/heads/main:refs/upstream/main"))
	again, err := Open(t.Context(), dir)
	require.NoError(t, err)
	_, err = again.RevParse(t.Context(), "refs/upstream/main")
	require.NoError(t, err)

	// What the fetch wrote is private too.
	require.NoError(t, filepath.WalkDir(dir, func(path string, _ os.DirEntry, walkErr error) error {
		require.NoError(t, walkErr)
		info, statErr := os.Lstat(path)
		require.NoError(t, statErr)
		assert.Zero(t, info.Mode().Perm()&0o077, "%s is %v", path, info.Mode().Perm())
		return nil
	}))
}

func TestGitNeverPrompts(t *testing.T) {
	// gh's helper finds nothing; an askpass program would leave a marker.
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "asked")
	writeScript(t, filepath.Join(bin, "gh"), "#!/usr/bin/env bash\nexit 0\n")
	askpass := filepath.Join(bin, "askpass")
	writeScript(t, askpass, "#!/usr/bin/env bash\ntouch "+marker+"\necho secret\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSH_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	t.Setenv("GIT_ASKPASS", askpass)
	t.Setenv("DISPLAY", ":0")

	r := &Repo{Dir: t.TempDir()}
	cmd := r.git(t.Context(), "credential", "fill")
	cmd.Stdin = strings.NewReader("protocol=https\nhost=example.invalid\n\n")
	_, err := runGit(cmd)
	assert.NoFileExists(t, marker, "git ran an askpass program")
	assert.Error(t, err, "git found a credential")
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(body), 0o700)) //nolint:gosec // a test script must be executable
}

func TestOpenTightensAnExistingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "x.git")
	require.NoError(t, os.Mkdir(dir, 0o755)) //nolint:gosec // deliberately loose, for Open to fix
	_, err := Open(t.Context(), dir)
	require.NoError(t, err)
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestFetchAndMerge(t *testing.T) {
	f := newFixture(t)
	releaseHead := f.commit(upstream, "release-4.0", map[string]string{"r.go": "package a\n"})
	pr1 := f.forkPR(fork, 1, "main", map[string]string{"b.go": "package a\n\nconst B = 2\n"})
	pr2 := f.forkPR(fork, 2, "main", map[string]string{"c.go": "package a\n\nconst C = 1\n"})
	f.forkPR(fork, 3, "main", map[string]string{"a.go": "package a\n\nconst A = 3\n"})
	f.forkPR(fork, 4, "main", map[string]string{"a.go": "package a\n\nconst A = 4\n"})
	r := openFixtureRepo(t, f)
	ctx := t.Context()

	require.NoError(t, r.Fetch(ctx, upstream, "refs/heads/main:refs/upstream/main", "refs/heads/release-4.0:refs/upstream/release-4.0"))
	require.NoError(t, r.Fetch(ctx, fork,
		"refs/pull/1/head:refs/ghsa/G/1", "refs/pull/2/head:refs/ghsa/G/2",
		"refs/pull/3/head:refs/ghsa/G/3", "refs/pull/4/head:refs/ghsa/G/4"))
	got, err := r.RevParse(ctx, "refs/upstream/release-4.0")
	require.NoError(t, err)
	assert.Equal(t, releaseHead, got)
	got, err = r.RevParse(ctx, "refs/ghsa/G/1")
	require.NoError(t, err)
	assert.Equal(t, pr1, got)

	tree, conflicts, err := r.MergeTree(ctx, "refs/ghsa/G/1", "refs/ghsa/G/2")
	require.NoError(t, err)
	assert.Nil(t, conflicts)
	merge, err := r.CommitTree(ctx, tree, pr1, pr2)
	require.NoError(t, err)
	mergeTree, err := r.RevParse(ctx, merge+"^{tree}")
	require.NoError(t, err)
	assert.Equal(t, tree, mergeTree)
	parents, err := r.git(ctx, "rev-list", "--parents", "-n1", merge).Output()
	require.NoError(t, err)
	assert.Equal(t, merge+" "+pr1+" "+pr2+"\n", string(parents))

	tree, conflicts, err = r.MergeTree(ctx, "refs/ghsa/G/3", "refs/ghsa/G/4")
	require.NoError(t, err)
	assert.Equal(t, []string{"a.go"}, conflicts)
	assert.NotEmpty(t, tree)

	_, _, err = r.MergeTree(ctx, "refs/ghsa/G/1", "refs/ghsa/G/9")
	require.Error(t, err)
	_, err = r.RevParse(ctx, "refs/ghsa/G/9")
	require.Error(t, err)
}

func TestFetchIgnoresTags(t *testing.T) {
	f := newFixture(t)
	f.git(f.url(upstream), "tag", "v1", "main")
	f.forkPR(fork, 1, "main", map[string]string{"b.go": "package a\n\nconst B = 2\n"})
	// The fork's v1 is a different commit from upstream's, as a fork's tags can be.
	f.git(f.url(fork), "tag", "v1", "refs/pull/1/head")
	r := openFixtureRepo(t, f)
	ctx := t.Context()

	require.NoError(t, r.Fetch(ctx, upstream, "refs/heads/main:refs/upstream/main"))
	require.NoError(t, r.Fetch(ctx, fork, "refs/pull/1/head:refs/ghsa/G/1"))
	_, err := r.RevParse(ctx, "refs/tags/v1")
	require.Error(t, err, "a tag was fetched")
}

func TestCommitTreeNeverSigns(t *testing.T) {
	f := newFixture(t)
	r := openFixtureRepo(t, f)
	ctx := t.Context()
	require.NoError(t, r.Fetch(ctx, upstream, "refs/heads/main:refs/upstream/main"))
	// Even if the repository's own config asks for signing, nothing is signed
	// (gpg.program "false" would fail any attempt).
	fixtureGit(t, r.Dir, "config", "commit.gpgsign", "true")
	fixtureGit(t, r.Dir, "config", "gpg.program", "false")

	tree, err := r.RevParse(ctx, "refs/upstream/main^{tree}")
	require.NoError(t, err)
	commit, err := r.CommitTree(ctx, tree, "refs/upstream/main")
	require.NoError(t, err)
	body := fixtureGit(t, r.Dir, "cat-file", "commit", commit)
	assert.NotContains(t, body, "gpgsig")
	assert.Contains(t, body, "author ghsa-manager <ghsa-manager@localhost.invalid>")
	assert.Contains(t, body, "\n\nrehearsal")
}

func TestNoCredentialHelperWritten(t *testing.T) {
	f := newFixture(t)
	r := openFixtureRepo(t, f)
	require.NoError(t, r.Fetch(t.Context(), upstream, "refs/heads/main:refs/upstream/main"))

	cmd := exec.CommandContext(t.Context(), "git", "config", "--file", filepath.Join(r.Dir, "config"), "--get-all", "credential.helper") //nolint:gosec // a test temp dir
	cmd.Env = gitEnv()
	out, err := cmd.Output()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "git config finds no credential.helper")
	assert.Equal(t, 1, exit.ExitCode())
	assert.Empty(t, string(out))
}

func TestGitArgs(t *testing.T) {
	// None of these may reach the rehearsal's git.
	t.Setenv("GIT_DIR", "/elsewhere/.git")
	t.Setenv("GIT_CONFIG_GLOBAL", "/home/u/.gitconfig")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'credential.helper'='store'")
	t.Setenv("GH_TOKEN", "t1")
	t.Setenv("GITHUB_TOKEN", "t2")
	t.Setenv("GIT_ASKPASS", "/usr/bin/ksshaskpass")
	t.Setenv("SSH_ASKPASS", "/usr/bin/ksshaskpass")
	// Nor anything that writes traffic out or stops checking GitHub's certificate.
	tracing := []string{"GIT_TRACE", "GIT_TRACE_CURL", "GIT_TRACE_REDACT", "GIT_TRACE_PACKET",
		"GIT_TRACE2_EVENT", "GIT_CURL_VERBOSE", "GIT_SSL_NO_VERIFY"}
	for _, name := range tracing {
		t.Setenv(name, "1")
	}
	r := &Repo{Dir: "/r.git"}
	cmd := r.git(t.Context(), "fetch", "x")

	assert.Equal(t, []string{"-C", "/r.git"}, cmd.Args[1:3])
	assert.Equal(t, []string{"fetch", "x"}, cmd.Args[len(cmd.Args)-2:])
	assertInOrder(t, cmd.Args,
		"-c", "credential.helper=",
		"-c", "credential.helper=!gh auth git-credential",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgsign=false",
	)
	assert.Contains(t, cmd.Args, "user.name=ghsa-manager")
	assert.Contains(t, cmd.Args, "user.email=ghsa-manager@localhost.invalid")

	// Compare single variables, so a failure never prints the whole environment.
	assert.Equal(t, []string{"0"}, envValues(cmd.Env, "GIT_TERMINAL_PROMPT"))
	assert.Equal(t, []string{"1"}, envValues(cmd.Env, "GIT_CONFIG_NOSYSTEM"))
	assert.Equal(t, []string{"/dev/null"}, envValues(cmd.Env, "GIT_CONFIG_GLOBAL"))
	assert.Equal(t, []string{""}, envValues(cmd.Env, "GIT_ASKPASS"))
	for _, name := range append([]string{"GIT_DIR", "GIT_CONFIG_PARAMETERS", "GH_TOKEN", "GITHUB_TOKEN", "SSH_ASKPASS"}, tracing...) {
		assert.Empty(t, envValues(cmd.Env, name), name)
	}
}

// envValues returns every value env gives name.
func envValues(env []string, name string) []string {
	var vals []string
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == name {
			vals = append(vals, v)
		}
	}
	return vals
}

// assertInOrder asserts want appears in args as a contiguous run.
func assertInOrder(t *testing.T, args []string, want ...string) {
	t.Helper()
	for i := range args {
		if slices.Equal(args[i:min(i+len(want), len(args))], want) {
			return
		}
	}
	t.Errorf("%q does not contain %q in order", args, want)
}

func TestLockSerialises(t *testing.T) {
	r := &Repo{Dir: filepath.Join(t.TempDir(), "x.git")}
	unlock, err := r.Lock(t.Context())
	require.NoError(t, err)

	got := make(chan error, 1)
	go func() {
		unlock2, err := r.Lock(t.Context())
		if err == nil {
			err = unlock2()
		}
		got <- err
	}()
	select {
	case <-got:
		t.Fatal("a second Lock returned while the first was held")
	case <-time.After(100 * time.Millisecond):
	}
	require.NoError(t, unlock())
	select {
	case err := <-got:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("a second Lock didn't return after the first unlocked")
	}
}

func TestLockGivesUpWhenCancelled(t *testing.T) {
	r := &Repo{Dir: filepath.Join(t.TempDir(), "x.git")}
	unlock, err := r.Lock(t.Context())
	require.NoError(t, err)
	defer func() { require.NoError(t, unlock()) }()

	ctx, cancel := context.WithCancel(t.Context())
	got := make(chan error, 1)
	go func() {
		unlock2, err := r.Lock(ctx)
		if err == nil {
			err = errors.Join(errors.New("a second Lock took the held lock"), unlock2())
		}
		got <- err
	}()
	select {
	case <-got:
		t.Fatal("a second Lock returned before it was cancelled")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-got:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled Lock didn't return while another held the lock")
	}
}
