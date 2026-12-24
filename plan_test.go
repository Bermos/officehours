package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests live in one fixed week. Commits are made on Saturday night and
// pushed on Monday at noon.
var (
	friday   = time.Date(2026, 3, 6, 10, 0, 0, 0, time.UTC)
	saturday = time.Date(2026, 3, 7, 22, 0, 0, 0, time.UTC)
	monday   = time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
)

func run1(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func g(t *testing.T, args ...string) string { t.Helper(); return run1(t, nil, args...) }

func commitAt(t *testing.T, msg string, when time.Time) string {
	t.Helper()
	d := when.Format(time.RFC3339)
	run1(t, []string{"GIT_AUTHOR_DATE=" + d, "GIT_COMMITTER_DATE=" + d}, "commit", "-q", "--allow-empty", "-m", msg)
	return g(t, "rev-parse", "HEAD")
}

// newRepo makes a repo with one Friday commit pushed to origin/main and changes
// into it.
func newRepo(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	g(t, "config", "--global", "user.name", "Test")
	g(t, "config", "--global", "user.email", "test@example.com")
	g(t, "config", "--global", "init.defaultBranch", "main")
	g(t, "init", "-q", filepath.Join(dir, "repo"))
	t.Chdir(filepath.Join(dir, "repo"))
	commitAt(t, "base", friday)
	addRemote(t, "origin")
	g(t, "push", "-q", "-u", "origin", "main")
	g(t, "remote", "set-head", "origin", "main")
}

func addRemote(t *testing.T, name string) {
	t.Helper()
	dir := t.TempDir()
	g(t, "init", "-q", "--bare", dir)
	g(t, "remote", "add", name, dir)
}

func testOptions(edit func(*Options)) Options {
	o := defaultOptions()
	o.TZ, o.Holidays, o.Branch = "UTC", "", "main"
	if edit != nil {
		edit(&o)
	}
	return o
}

func mustPlan(t *testing.T, o Options) *Plan {
	t.Helper()
	p, err := plan(t, o)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func plan(t *testing.T, o Options) (*Plan, error) {
	t.Helper()
	remotes, err := listRemotes()
	if err != nil {
		t.Fatal(err)
	}
	if err := o.resolve(remotes); err != nil {
		return nil, err
	}
	return buildPlan(o, remotes, 1, monday)
}

func subjects(p *Plan) string {
	var s []string
	for _, it := range p.Items {
		s = append(s, it.Subject())
	}
	return strings.Join(s, " ")
}

func TestUnpushedCommits(t *testing.T) {
	newRepo(t)
	os.WriteFile("f", []byte("content"), 0o644)
	g(t, "add", "f")
	commitAt(t, "one", saturday)
	old := commitAt(t, "two", saturday.Add(time.Minute))

	p := mustPlan(t, testOptions(nil))
	if subjects(p) != "one two" || p.Changed != 2 || p.Blocked {
		t.Fatalf("got %q, %+v", subjects(p), p)
	}
	if g(t, "rev-parse", "main") != old {
		t.Fatal("planning must not change anything")
	}
	tip, backup, err := p.Apply()
	if err != nil {
		t.Fatal(err)
	}
	if g(t, "rev-parse", "main") != tip || g(t, "rev-parse", backup) != old {
		t.Fatal("branch or backup is wrong")
	}
	if s := g(t, "status", "--porcelain"); s != "" {
		t.Fatalf("working tree is dirty: %s", s)
	}
	// What was previewed is what was written.
	dates := strings.Fields(g(t, "log", "--reverse", "--format=%at %ct", "origin/main..main"))
	for i, it := range p.Items {
		want := fmt.Sprint(it.When.Unix())
		if dates[2*i] != want || dates[2*i+1] != want {
			t.Fatalf("commit %d has dates %v, want %s", i, dates[2*i:2*i+2], want)
		}
	}
	if again := mustPlan(t, testOptions(nil)); again.Changed != 0 {
		t.Fatal("a second run should have nothing to do")
	}
}

func TestExcludeRemote(t *testing.T) {
	newRepo(t)
	addRemote(t, "backup")
	g(t, "switch", "-qc", "feature")
	commitAt(t, "one", saturday)
	g(t, "push", "-q", "backup", "feature")
	onFeature := func(o *Options) { o.Branch = "feature" }
	excluded := func(o *Options) { o.Branch = "feature"; o.Exclude = []string{"backup"} }

	p := mustPlan(t, testOptions(onFeature))
	if !p.Blocked || !slices.Equal(p.Pushed, []string{"backup/feature"}) {
		t.Fatalf("want blocked by backup/feature, got %v %v", p.Blocked, p.Pushed)
	}
	if _, _, err := p.Apply(); err == nil {
		t.Fatal("a blocked plan must not apply")
	}
	if p := mustPlan(t, testOptions(excluded)); p.Blocked || subjects(p) != "one" {
		t.Fatalf("got blocked=%v %q", p.Blocked, subjects(p))
	}

	// Tracking the excluded remote must not hide the commits either.
	g(t, "branch", "-q", "--set-upstream-to=backup/feature")
	if p := mustPlan(t, testOptions(onFeature)); len(p.Items) != 0 {
		t.Fatalf("got %q", subjects(p))
	}
	if p := mustPlan(t, testOptions(excluded)); subjects(p) != "one" || p.Range != "beyond origin/main" {
		t.Fatalf("got %q %s", subjects(p), p.Range)
	}

	// Same through git config, which may name remotes this repo doesn't have.
	g(t, "config", "--add", excludeKey, "elsewhere")
	g(t, "config", "--add", excludeKey, "backup")
	if p := mustPlan(t, testOptions(onFeature)); subjects(p) != "one" {
		t.Fatalf("config ignored, got %q", subjects(p))
	}

	// Excluding one remote doesn't unprotect the others.
	g(t, "push", "-q", "origin", "feature")
	if p := mustPlan(t, testOptions(excluded)); !p.Blocked {
		t.Fatal("origin/feature must still block")
	}
	if _, err := plan(t, testOptions(func(o *Options) { o.Exclude = []string{"bakcup"} })); err == nil {
		t.Fatal("want an error for an unknown remote")
	}
}

func TestFrom(t *testing.T) {
	newRepo(t)
	commitAt(t, "one", saturday)
	two := commitAt(t, "two", saturday.Add(time.Minute))
	commitAt(t, "three", saturday.Add(2*time.Minute))
	g(t, "push", "-q")

	for _, from := range []string{two, two[:7], "HEAD~1"} {
		p := mustPlan(t, testOptions(func(o *Options) { o.From = from }))
		// Asking for a commit is consent, but the push state is still reported.
		if subjects(p) != "two three" || p.Blocked || len(p.Pushed) == 0 {
			t.Fatalf("%s: got %q blocked=%v pushed=%v", from, subjects(p), p.Blocked, p.Pushed)
		}
	}
	if p := mustPlan(t, testOptions(func(o *Options) { o.From = "HEAD" })); subjects(p) != "three" {
		t.Fatalf("got %q", subjects(p))
	}
	if _, _, err := mustPlan(t, testOptions(func(o *Options) { o.From = two })).Apply(); err != nil {
		t.Fatal(err)
	}
	if got := g(t, "log", "--format=%s", "main"); got != "three\ntwo\none\nbase" {
		t.Fatalf("history is now %q", got)
	}
	g(t, "switch", "-q", "--orphan", "other")
	other := commitAt(t, "unrelated", saturday)
	for _, bad := range []string{"nope", other, "--all"} {
		if _, err := plan(t, testOptions(func(o *Options) { o.From = bad })); err == nil {
			t.Errorf("--from %s: want an error", bad)
		}
	}
	if _, err := plan(t, testOptions(func(o *Options) { o.From, o.Upstream = two, "origin/main" })); err == nil {
		t.Error("--from with --upstream: want an error")
	}
}

func TestFromRootWithoutRemotes(t *testing.T) {
	newRepo(t)
	g(t, "remote", "remove", "origin")
	g(t, "switch", "-q", "--orphan", "fresh")
	root := commitAt(t, "root", saturday)
	commitAt(t, "next", saturday)
	p := mustPlan(t, testOptions(func(o *Options) { o.Branch, o.From = "fresh", root }))
	if subjects(p) != "root next" {
		t.Fatalf("got %q", subjects(p))
	}
	if _, _, err := p.Apply(); err != nil {
		t.Fatal(err)
	}
}

// Commits merged in from elsewhere belong to someone else.
func TestFromLeavesMergedCommitsAlone(t *testing.T) {
	newRepo(t)
	g(t, "switch", "-qc", "feature")
	mine := commitAt(t, "mine", saturday)
	g(t, "switch", "-q", "main")
	theirs := commitAt(t, "theirs", saturday)
	g(t, "switch", "-q", "feature")
	d := "GIT_COMMITTER_DATE=" + saturday.Format(time.RFC3339)
	run1(t, []string{d, "GIT_AUTHOR_DATE=" + saturday.Format(time.RFC3339)}, "merge", "-q", "--no-ff", "-m", "merge", "main")

	p := mustPlan(t, testOptions(func(o *Options) { o.Branch, o.From = "feature", mine }))
	if subjects(p) != "mine merge" {
		t.Fatalf("got %q", subjects(p))
	}
	if _, _, err := p.Apply(); err != nil {
		t.Fatal(err)
	}
	if g(t, "rev-parse", "feature^2") != theirs {
		t.Fatal("merged commit was rewritten")
	}
}

func TestKeepsContentVerbatim(t *testing.T) {
	newRepo(t)
	msg := filepath.Join(t.TempDir(), "msg")
	for i, m := range []string{"no newline at end", "many\n\n\n", "latin1 \xe9\n"} {
		os.WriteFile(msg, []byte(m), 0o644)
		enc := "UTF-8"
		if i == 2 {
			enc = "ISO-8859-1"
		}
		sha := g(t, "-c", "i18n.commitEncoding="+enc, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-F", msg)
		g(t, "reset", "-q", "--hard", sha)
	}
	strip := func(rev string) string { // everything but parents and idents
		raw, err := gitIn(nil, "", "cat-file", "commit", rev)
		if err != nil {
			t.Fatal(err)
		}
		head, body, _ := strings.Cut(raw, "\n\n")
		return fmt.Sprintf("%v %q", strings.Contains(head, "encoding ISO-8859-1"), body)
	}
	var before []string
	for i := range 3 {
		before = append(before, strip(fmt.Sprintf("HEAD~%d", i)))
	}
	if _, _, err := mustPlan(t, testOptions(func(o *Options) { o.From = "HEAD~2" })).Apply(); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if got := strip(fmt.Sprintf("HEAD~%d", i)); got != before[i] {
			t.Errorf("HEAD~%d: %s became %s", i, before[i], got)
		}
	}
}

func TestUntouchedCommitsKeepTheirHash(t *testing.T) {
	newRepo(t)
	kept := commitAt(t, "in hours", friday.Add(time.Hour))
	commitAt(t, "late", saturday)
	p := mustPlan(t, testOptions(nil))
	if p.Items[0].Rewritten || !p.Items[1].Rewritten {
		t.Fatalf("got %+v", p.Items)
	}
	if _, _, err := p.Apply(); err != nil {
		t.Fatal(err)
	}
	if g(t, "rev-parse", "main^") != kept {
		t.Fatal("commit inside working hours got a new hash")
	}
}

func TestRemoteOf(t *testing.T) {
	remotes := []string{"origin", "team", "team/fork"}
	for ref, want := range map[string]string{
		"refs/remotes/team/fork/main": "team/fork", "refs/remotes/team/main": "team",
		"refs/remotes/gone/main": "", "refs/heads/origin/main": "",
	} {
		if got := remoteOf(ref, remotes); got != want {
			t.Errorf("remoteOf(%s) = %q, want %q", ref, got, want)
		}
	}
}

func TestParseFlags(t *testing.T) {
	o, err := parseFlags([]string{"--exclude-remote", "a", "--exclude-remote=b", "--from", "abc", "-i", "topic"})
	if err != nil || !slices.Equal(o.Exclude, []string{"a", "b"}) || o.From != "abc" || !o.Interactive || o.Branch != "topic" {
		t.Fatalf("got %+v, %v", o, err)
	}
	if _, err := parseFlags([]string{"topic", "-n"}); err == nil {
		t.Fatal("a flag after the branch must not be ignored silently")
	}
}
