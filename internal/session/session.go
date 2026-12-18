// Package session opens an advisory's interactive Claude Code session: a tmux
// window running Claude in the security checkout, one per advisory, and one
// more for the release set. Opening it again switches to the window if it's
// still there, or resumes the session if not. Modelled on todaydeck's
// internal/workspace.
//
// Claude runs with no MCP servers, both when starting and when resuming. Its
// command line carries only GHSA IDs, set positions, the upstream and mirror,
// links, forks' names, the open checklist items' names and fixed rule text:
// never an advisory's title or description.
package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/Joibel/ghsa-manager/internal/gh"
	"github.com/Joibel/ghsa-manager/internal/model"
)

// ClaudeCmd is Claude Code's command.
const ClaudeCmd = "claude"

// windowKey is the tmux window option that tags a window with its advisory's
// GHSA ID, or ReleaseKey.
const windowKey = "@ghsa_key"

// ReleaseKey is the release set session's window name, @ghsa_key and session
// ID seed.
const ReleaseKey = "release-set"

// ErrNoTmux means ghsa-manager isn't running inside tmux.
var ErrNoTmux = errors.New("not inside tmux: run ghsa-manager in tmux to open a Claude session")

// namespace makes Claude session IDs from advisories, so the same advisory
// always resumes the same session.
var namespace = uuid.MustParse("0c2b87e8-d6ee-4f20-ba74-a72ca01476a3") //nolint:gochecknoglobals // a constant UUID

// noMCP is the claude flags that load no MCP servers at all: none from the
// user's or project's config, no claude.ai connectors, no plugins'.
var noMCP = []string{"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`} //nolint:gochecknoglobals // fixed flags

// Run runs a command in dir and returns its stdout.
type Run func(ctx context.Context, dir, name string, args ...string) (string, error)

// Opener opens advisories' Claude sessions.
type Opener struct {
	Run Run
	// Upstream and Mirror are the TUI's repositories, passed on to the
	// session's request-cve.
	Upstream gh.Repo
	Mirror   gh.Repo
	// Checkout is the security checkout, where every session runs. It must be
	// an absolute path to an existing directory; it is never created.
	Checkout string
	// ClaudeHome is Claude Code's config directory (~/.claude), for finding
	// session transcripts.
	ClaudeHome string
	// ClaudeConfigDir is ghsa-manager's $CLAUDE_CONFIG_DIR, or "" when it's
	// unset. The window runs with the tmux server's environment, so it is
	// passed on: the session's transcripts then land under ClaudeHome.
	ClaudeConfigDir string
	// Self is ghsa-manager's own executable, for the session's request-cve.
	Self string
	// Pane is ghsa-manager's own tmux pane ($TMUX_PANE): a switch goes to the
	// client showing it, in that client's own session.
	Pane string
	// InTmux reports whether ghsa-manager is running in tmux.
	InTmux bool
}

// SessionID is the advisory's Claude session ID, the same every time.
func SessionID(upstream gh.Repo, ghsa string) string { //nolint:revive // the interface's name: it is Claude's session ID, not this package's
	return uuid.NewSHA1(namespace, []byte(upstream.String()+"/"+ghsa)).String()
}

// Open opens a's Claude session and returns a line saying what it did. open
// is the checklist's open items, for a new session's prompt.
func (o *Opener) Open(ctx context.Context, a model.Advisory, open []model.Item) (string, error) {
	return o.openWindow(ctx, a.ID, Prompt(o, a, open))
}

// OpenRelease opens the release set's Claude session and returns a line saying
// what it did. set is the set's advisories in merge order, for a new session's
// prompt.
func (o *Opener) OpenRelease(ctx context.Context, set []model.Advisory) (string, error) {
	return o.openWindow(ctx, ReleaseKey, ReleasePrompt(o, set))
}

// openWindow switches to key's window if it's open, or else opens one running
// Claude: resuming key's session if there is one, or starting it with prompt.
// key is the window's name, its @ghsa_key and its session ID's seed.
func (o *Opener) openWindow(ctx context.Context, key, prompt string) (string, error) {
	if !o.InTmux {
		return "", ErrNoTmux
	}
	target, found, err := o.findWindow(ctx, key)
	if err != nil {
		return "", err
	}
	if found {
		if err = o.switchTo(ctx, target); err != nil {
			return "", err
		}
		return "Switched to " + key, nil
	}
	switch {
	case !filepath.IsAbs(o.Checkout):
		return "", fmt.Errorf(`the checkout %q isn't an absolute path; set "checkout" in the config`, o.Checkout)
	case !isDir(o.Checkout):
		return "", fmt.Errorf(`the checkout %s is missing; set "checkout" in the config`, o.Checkout)
	}
	id := SessionID(o.Upstream, key)
	resumed := o.sessionExists(id)
	claude := append([]string{ClaudeCmd}, noMCP...)
	if resumed {
		claude = append(claude, "--resume", id)
	} else {
		// --mcp-config takes several values: "--" ends them, or the prompt
		// would be read as one.
		claude = append(claude, "--session-id", id, "--", prompt)
	}
	// Claude retitles the terminal from the conversation, which would carry
	// advisory details into the window's name and the outer terminal's title.
	args := []string{"new-window", "-P", "-F", "#{window_id}", "-n", key, "-c", o.Checkout,
		"-e", "CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1"}
	if o.ClaudeConfigDir != "" {
		args = append(args, "-e", "CLAUDE_CONFIG_DIR="+o.ClaudeConfigDir)
	}
	win, err := o.Run(ctx, "", "tmux", append(args, shellJoin(claude))...)
	if err != nil {
		return "", err
	}
	win = strings.TrimSpace(win)
	// The window's name stays the key: nothing in it may rename it or set its
	// pane's title.
	for _, opt := range [][]string{{windowKey, key}, {"allow-rename", "off"}, {"allow-set-title", "off"}} {
		if _, err = o.Run(ctx, "", "tmux", "set-option", "-w", "-t", win, opt[0], opt[1]); err != nil {
			return "", err
		}
	}
	if resumed {
		return "Resumed Claude on " + key, nil
	}
	return "Started Claude on " + key, nil
}

// findWindow returns the tmux window already open for key.
func (o *Opener) findWindow(ctx context.Context, key string) (string, bool, error) {
	out, err := o.Run(ctx, "", "tmux", "list-windows", "-a", "-F", "#{window_id} #{"+windowKey+"}")
	if err != nil {
		return "", false, err
	}
	for line := range strings.Lines(out) {
		target, k, _ := strings.Cut(strings.TrimSpace(line), " ")
		if k == key {
			return target, true, nil
		}
	}
	return "", false, nil
}

func (o *Opener) sessionExists(id string) bool {
	matches, err := filepath.Glob(filepath.Join(o.ClaudeHome, "projects", "*", id+".jsonl"))
	return err == nil && len(matches) > 0
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// Prompt is a new session's first message: where the advisory's work is, what
// the checklist still needs, and the rules for embargoed work, loosened for a
// low advisory's public fix. It never contains the advisory's title or
// description.
func Prompt(o *Opener, a model.Advisory, open []model.Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This session is for the draft security advisory %s on %s: %s\n", a.ID, o.Upstream, a.URL)
	if a.Public() {
		b.WriteString("It is security work, and this session may be resumed over several days. " +
			"The advisory is low severity, so its fix is worked on in public, " +
			"but the advisory itself stays private until it's published.\n")
	} else {
		b.WriteString("It is embargoed security work, and this session may be resumed over several days.\n")
	}
	writeForkAndPRs(&b, "", a)
	if len(open) > 0 {
		names := make([]string, len(open))
		for i, it := range open {
			names[i] = string(it)
		}
		fmt.Fprintf(&b, "Its release checklist's open items are %s.\n", strings.Join(names, ", "))
	} else {
		b.WriteString("Every item of its release checklist is done or waived.\n")
	}
	writeRules(&b, o, a.ID)
	if a.Public() {
		writePublicRules(&b, o)
	}
	b.WriteString("\nStart by getting your bearings: read the advisory, its fix PRs and the state of this checkout. " +
		"Then ask Alan what to work on.")
	return b.String()
}

// writeForkAndPRs writes a's fork and fix PR links, each line starting with
// indent.
func writeForkAndPRs(b *strings.Builder, indent string, a model.Advisory) {
	switch {
	case a.FixedInPublic():
	case a.Fork != "" && a.Public():
		fmt.Fprintf(b, "%sIts fix is still in its temporary private fork, %s: https://github.com/%s\n", indent, a.Fork, a.Fork)
		fmt.Fprintf(b, "%sAs a low advisory, it should move to a public PR on the upstream.\n", indent)
	case a.Fork != "":
		fmt.Fprintf(b, "%sIts temporary private fork is %s: https://github.com/%s\n", indent, a.Fork, a.Fork)
	case a.Public():
		fmt.Fprintf(b, "%sIt has no public fix PR yet.\n", indent)
	default:
		fmt.Fprintf(b, "%sIt has no temporary private fork yet.\n", indent)
	}
	if len(a.PRs) > 0 {
		prs := make([]string, len(a.PRs))
		for i, p := range a.PRs {
			prs[i] = fmt.Sprintf("%s (base %s", p.URL, p.Base)
			if len(p.CherryPicks) > 0 {
				prs[i] += ", labelled for cherry-pick to " + strings.Join(p.CherryPicks, " and ")
			}
			if p.Merged {
				prs[i] += ", merged"
			}
			prs[i] += ")"
		}
		kind := ""
		if a.FixedInPublic() {
			kind = "public upstream PRs, "
		}
		fmt.Fprintf(b, "%sIts fix PRs are %s%s.\n", indent, kind, strings.Join(prs, ", "))
	} else if !a.Public() {
		fmt.Fprintf(b, "%sIt has no fix PRs yet.\n", indent)
	}
}

// writeRules writes the rules every session follows for embargoed work. ghsa
// is the session's advisory, or a placeholder for the release set's session.
func writeRules(b *strings.Builder, o *Opener, ghsa string) {
	api := fmt.Sprintf("repos/%s/security-advisories/%s", o.Upstream, ghsa)
	b.WriteString("\nThe rules for this session:\n")
	fmt.Fprintf(b, "Read the advisory with `gh api %s`.\n", api)
	fmt.Fprintf(b, "Change it only with `gh api -X PATCH %s`, and only after Alan agrees in this chat.\n", api)
	fmt.Fprintf(b, "Request a CVE only with `%s request-cve %s %s`.\n", shellJoin([]string{o.Self}), o.repoFlags(), ghsa)
	b.WriteString("Score an advisory with CVSS 4.0 (a `CVSS:4.0/...` vector), unless Alan has decided otherwise.\n")
	b.WriteString("GitHub gives each user one credit on an advisory, whatever roles they played: " +
		"suggest a credit only for someone who has none.\n")
	b.WriteString("Never post comments on the advisory (the reporter sees them and they can't be deleted), " +
		"never publish the advisory, and never change its state.\n")
	b.WriteString("Never put advisory details anywhere outside GitHub's private surfaces (the advisory and its " +
		"temporary private fork) and this session.\n")
	fmt.Fprintf(b, "Work only in this checkout, and never push to the public upstream, %s.\n", o.Upstream)
}

// writePublicRules writes the rules for a low advisory, whose fix is worked
// on in public. They loosen the rules above for the fix's PR only.
func writePublicRules(b *strings.Builder, o *Opener) {
	b.WriteString("\nThis advisory is low severity, so its fix goes in an ordinary public PR on " + o.Upstream.String() +
		", not in the temporary private fork. For that PR only, these rules loosen the ones above:\n")
	fmt.Fprintf(b, "- Only after Alan agrees in this chat, push a branch to Alan's own fork of %s and open a "+
		"draft PR against main, labelled `cherry-pick/X.Y` for each release-X.Y branch the fix needs. "+
		"Never push to %s itself.\n", o.Upstream, o.Upstream)
	b.WriteString("- The PR, its commits and its branch name describe the bug and the fix plainly, as an ordinary " +
		"bug fix: never the GHSA ID, the reporter, the proof of concept or any link to the advisory.\n")
	b.WriteString("- ghsa-manager finds the PR from a comment on the advisory that links to it. Once the PR is open, " +
		"give Alan a one-line comment to post on the advisory, such as " +
		"\"Fix opened as a draft PR on main, labelled for cherry-pick to 4.0 and 4.1: <PR URL>\".\n")
	b.WriteString("- Everything else about the advisory stays private, as above.\n")
}

// repoFlags are the flags naming ghsa-manager's repositories, for the
// commands a session runs.
func (o *Opener) repoFlags() string {
	return fmt.Sprintf("--upstream %s --mirror %s", o.Upstream, o.Mirror)
}

// ReleasePrompt is the release set session's first message: the set in merge
// order, the commands that show it and rehearse its merge, and the rules for
// embargoed work. It never contains the advisories' titles or descriptions.
func ReleasePrompt(o *Opener, set []model.Advisory) string {
	self := shellJoin([]string{o.Self})
	var b strings.Builder
	fmt.Fprintf(&b, "This session is for the release set on %s: the draft security advisories Alan plans to "+
		"merge in the next release, in merge order.\n", o.Upstream)
	b.WriteString("It is embargoed security work, and this session may be resumed over several days.\n")
	b.WriteString("When it started, the set was:\n")
	for i, a := range set {
		fmt.Fprintf(&b, "%d. %s %s\n", i+1, a.ID, a.URL)
		writeForkAndPRs(&b, "   ", a)
	}
	fmt.Fprintf(&b, "The set may have changed since: `%s status %s` shows the current one.\n", self, o.repoFlags())
	fmt.Fprintf(&b, "`%s rehearse %s` merges the set, in order, onto upstream's branches in a private local "+
		"repository, and prints how each advisory fares and the paths that conflict.\n", self, o.repoFlags())
	b.WriteString("The first rehearsal fetches upstream's whole history and can take several minutes, " +
		"so run it with a long timeout (or ask Alan to press M in ghsa-manager first).\n")
	writeRules(&b, o, "<GHSA-ID>")
	b.WriteString("Don't push to any fork's PR branch without Alan's say-so in this chat.\n")
	fmt.Fprintf(&b, "\nStart by running the rehearsal with `%s rehearse %s`. Then ask Alan which collision to look at.",
		self, o.repoFlags())
	return b.String()
}

// shellJoin quotes args for the shell tmux runs the window's command in.
func shellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}
