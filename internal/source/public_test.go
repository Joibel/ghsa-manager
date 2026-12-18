package source

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-github/v90/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Joibel/ghsa-manager/internal/gh"
	"github.com/Joibel/ghsa-manager/internal/mirror"
	"github.com/Joibel/ghsa-manager/internal/model"
)

const (
	lowFork  = "example/upstream-ghsa-1111-2222-3333"
	pubHead  = "5555555555555555555555555555555555555555"
	upPrefix = "/repos/example/upstream"
)

// fakePublic serves two low advisories: GHSA-1111-2222-3333 has a fork, and
// comments linking upstream PRs #100 (open, twice), #101 (merged) and #102
// (closed unmerged), and a PR elsewhere; GHSA-4444-5555-6666 has neither.
func fakePublic(t *testing.T) *Source {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(upPrefix+"/security-advisories", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `[
			{"ghsa_id":"GHSA-1111-2222-3333","severity":"low","created_at":"2026-10-01T00:00:00Z","private_fork":{"full_name":%q}},
			{"ghsa_id":"GHSA-4444-5555-6666","severity":"low","created_at":"2026-10-02T00:00:00Z"}]`, lowFork)
	})
	mux.HandleFunc(upPrefix+"/security-advisories/GHSA-1111-2222-3333/comments", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[
			{"id":1,"body":"Fix opened as a draft PR: https://github.com/example/upstream/pull/100"},
			{"id":2,"body":"Same as https://github.com/Example/Upstream/pull/100, merged as https://github.com/example/upstream/pull/101."},
			{"id":3,"body":"Abandoned https://github.com/example/upstream/pull/102; see https://github.com/example/other/pull/7"}]`)
	})
	mux.HandleFunc(upPrefix+"/security-advisories/GHSA-4444-5555-6666/comments", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"id":4,"body":"Thanks for the report."}]`)
	})
	mux.HandleFunc(upPrefix+"/git/matching-refs/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc(upPrefix+"/pulls/100", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"number":100,"state":"open","html_url":"https://github.com/example/upstream/pull/100",
			"head":{"sha":%q},"base":{"ref":"main"},"user":{"login":"fixer"},
			"labels":[{"name":"cherry-pick/4.1"},{"name":"area/controller"},{"name":"cherry-pick/4.0"}]}`, pubHead)
	})
	mux.HandleFunc(upPrefix+"/pulls/101", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"number":101,"state":"closed","merged":true,"html_url":"https://github.com/example/upstream/pull/101",
			"head":{"sha":"6666666666666666666666666666666666666666"},"base":{"ref":"release-4.2"}}`)
	})
	mux.HandleFunc(upPrefix+"/pulls/102", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"number":102,"state":"closed","merged":false,"base":{"ref":"main"}}`)
	})
	mux.HandleFunc(upPrefix+"/pulls/100/reviews", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `[{"user":{"login":"alice"},"state":"CHANGES_REQUESTED","commit_id":%q}]`, pubHead)
	})
	mux.HandleFunc(upPrefix+"/pulls/101/reviews", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[]`)
	})
	mux.HandleFunc(upPrefix+"/branches/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"name":"main","commit":{"sha":%q}}`, upMain)
	})
	mux.HandleFunc(upPrefix+"/branches/release-4.2", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"name":"release-4.2","commit":{"sha":%q}}`, upRel)
	})
	// The upstream's own CI, found by the PR's head.
	mux.HandleFunc(upPrefix+"/actions/workflows/ci-build.yaml/runs", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, pubHead, r.URL.Query().Get("head_sha"))
		assert.Equal(t, "pull_request", r.URL.Query().Get("event"))
		_, _ = fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":30,"head_sha":%q,"status":"completed",
			"conclusion":"success","html_url":"https://github.com/example/upstream/actions/runs/30"}]}`, pubHead)
	})
	mux.HandleFunc(upPrefix+"/actions/runs/30/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"total_count":1,"jobs":[{"id":40,"name":"Get changed files","status":"completed","conclusion":"success"}]}`)
	})
	// The fork is never read once the advisory is fixed in public.
	mux.HandleFunc("/repos/"+lowFork+"/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("read the fork: %s", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc(upPrefix+"/actions/jobs/40/logs", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/blob/40", http.StatusFound)
	})
	mux.HandleFunc("/blob/40", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "HEAD is now at abc Merge %s into %s\n", pubHead, upMain)
	})
	base := srv.URL + "/"
	c, err := gh.NewClient("tok", github.WithURLs(&base, &base))
	require.NoError(t, err)
	repos := gh.Repos{Upstream: gh.Repo{Owner: "example", Name: "upstream"}, Mirror: gh.Repo{Owner: "example", Name: "mirror"}}
	return New(c, mirror.NewFacts(c, srv.Client(), repos.Mirror), repos)
}

func TestFetch_PublicPRs(t *testing.T) {
	snap := fakePublic(t).Fetch(t.Context(), nil)
	require.NoError(t, snap.Err)
	require.Len(t, snap.Advisories, 2)

	a := snap.Advisories[0]
	assert.Equal(t, "GHSA-1111-2222-3333", a.ID)
	assert.Equal(t, model.SeverityLow, a.Severity)
	assert.Equal(t, lowFork, a.Fork, "the fork is still recorded")
	assert.Equal(t, "example/upstream", a.PRRepo)
	assert.True(t, a.FixedInPublic())
	require.Len(t, a.PRs, 2, "#100 once, #101 merged, #102 left out, other repos' PRs ignored")

	open := a.PRs[0]
	assert.Equal(t, 100, open.Number)
	assert.True(t, open.Public)
	assert.False(t, open.Merged)
	assert.Equal(t, "fixer", open.Author)
	assert.Equal(t, []string{"release-4.1", "release-4.0"}, open.CherryPicks)
	assert.Equal(t, []model.Review{{User: "alice", State: "CHANGES_REQUESTED", CommitID: pubHead}}, open.Reviews)
	assert.Equal(t, model.CIGreen, open.CI.State, "the upstream run shows the base it merged")
	assert.Equal(t, "https://github.com/example/upstream/actions/runs/30", open.CI.RunURL)
	assert.Equal(t, upMain, open.CI.CurrentBaseSHA)

	merged := a.PRs[1]
	assert.Equal(t, 101, merged.Number)
	assert.True(t, merged.Merged)
	assert.Equal(t, model.CINever, merged.CI.State, "a merged PR's CI isn't read")
	assert.Equal(t, model.NeedsReview, a.Status())

	b := snap.Advisories[1]
	assert.Empty(t, b.PRs)
	assert.Empty(t, b.PRRepo)
	assert.Equal(t, model.NoPublicPR, b.Status())
}
