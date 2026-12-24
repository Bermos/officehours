package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Plan is a fully worked out rewrite. Nothing has been changed until Apply, and
// Apply does exactly what the plan says, so a preview can be trusted.
type Plan struct {
	Branch   string
	Ref      string
	Tip      string
	Range    string // human description, e.g. "beyond origin/main"
	Deadline time.Time
	Loc      *time.Location
	Items    []Item // oldest first
	Changed  int    // items that get a new date
	Pushed   []string
	Blocked  bool // rewriting would touch published commits without consent
	Sign     bool
}

// Item is one commit in the plan.
type Item struct {
	commit
	When      time.Time
	Changed   bool // gets a new date
	Rewritten bool // gets a new hash: changed itself, or an ancestor did
	InHours   bool // the original date is inside working hours
}

func (it Item) losesSignature(sign bool) bool { return it.Signed && it.Rewritten && !sign }

func buildPlan(o Options, remotes []string, seed uint64, now time.Time) (*Plan, error) {
	s, err := o.schedule(seed)
	if err != nil {
		return nil, err
	}
	deadline, err := parseBy(o.By, now, s.Loc)
	if err != nil {
		return nil, err
	}
	p := &Plan{Branch: o.Branch, Ref: "refs/heads/" + o.Branch, Deadline: deadline, Loc: s.Loc}
	switch o.Sign {
	case "auto":
		p.Sign = configBool("commit.gpgsign")
	case "always":
		p.Sign = true
	case "never":
	default:
		return nil, errors.New("--sign must be auto, always or never")
	}
	if p.Tip, err = git("rev-parse", "--verify", p.Ref); err != nil {
		return nil, fmt.Errorf("no local branch %q", o.Branch)
	}

	var shas []string
	var floor time.Time
	if o.From != "" {
		if o.Upstream != "" {
			return nil, errors.New("--from and --upstream both choose where to start; use one")
		}
		shas, floor, err = rangeFrom(o.From, p.Tip, o.Branch)
		p.Range = "from " + o.From
	} else {
		var base, label string
		if base, label, err = resolveBase(o, remotes); err != nil {
			return nil, err
		}
		shas, floor, err = rangeAfter(base, p.Tip)
		p.Range = "beyond " + label
	}
	if err != nil {
		return nil, err
	}
	if len(shas) == 0 {
		return p, nil
	}

	commits, err := readCommits(shas)
	if err != nil {
		return nil, err
	}
	orig := make([]time.Time, len(commits))
	for i, c := range commits {
		orig[i] = c.Author.When
	}
	planned, err := s.Plan(orig, floor, deadline)
	if err != nil {
		return nil, err
	}
	rewritten := map[string]bool{}
	for i, c := range commits {
		it := Item{commit: c, When: planned[i], InHours: s.InHours(c.Author.When)}
		it.Changed = !planned[i].Equal(c.Author.When) || !c.Committer.When.Equal(c.Author.When)
		it.Rewritten = it.Changed
		for _, parent := range c.Parents {
			it.Rewritten = it.Rewritten || rewritten[parent]
		}
		if it.Changed {
			p.Changed++
		}
		rewritten[c.SHA] = it.Rewritten
		p.Items = append(p.Items, it)
	}
	if p.Pushed, err = publishedOn(p.Items, p.Tip, o.included(remotes), remotes); err != nil {
		return nil, err
	}
	p.Blocked = len(p.Pushed) > 0 && o.From == "" && !o.Force
	return p, nil
}

// rangeFrom returns from and everything on the branch that descends from it.
// Commits that were merged in from elsewhere don't descend from it, so they are
// left alone.
func rangeFrom(from, tip, branch string) ([]string, time.Time, error) {
	var floor time.Time
	sha, err := resolveCommit(from)
	if err != nil {
		return nil, floor, err
	}
	if _, err := git("merge-base", "--is-ancestor", sha, tip); err != nil {
		return nil, floor, fmt.Errorf("%s is not on branch %s", from, branch)
	}
	list, err := git("rev-list", "--reverse", "--topo-order", "--ancestry-path", sha+".."+tip)
	if err != nil {
		return nil, floor, err
	}
	first, err := readCommits([]string{sha})
	if err != nil {
		return nil, floor, err
	}
	parents, err := readCommits(first[0].Parents)
	if err != nil {
		return nil, floor, err
	}
	for _, c := range parents { // none for a root commit: no floor
		if c.Committer.When.After(floor) {
			floor = c.Committer.When
		}
	}
	return append([]string{sha}, strings.Fields(list)...), floor, nil
}

func rangeAfter(base, tip string) ([]string, time.Time, error) {
	list, err := git("rev-list", "--reverse", "--topo-order", base+".."+tip)
	if err != nil {
		return nil, time.Time{}, err
	}
	c, err := readCommits([]string{base})
	if err != nil {
		return nil, time.Time{}, err
	}
	return strings.Fields(list), c[0].Committer.When, nil
}

func resolveCommit(rev string) (string, error) {
	if strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("bad revision %q", rev)
	}
	sha, err := git("rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		if strings.Contains(err.Error(), "ambiguous") {
			return "", fmt.Errorf("%q matches more than one object; use a longer hash", rev)
		}
		return "", fmt.Errorf("no commit %q", rev)
	}
	return sha, nil
}

// resolveBase finds the commit after which "your" commits start: the
// branch's own upstream if it has one (= your unpushed commits), otherwise
// the remote's default branch (= everything on your new branch). Excluded
// remotes are never picked, unless named with --upstream.
func resolveBase(o Options, remotes []string) (base, label string, err error) {
	included := o.included(remotes)
	label = o.Upstream
	if label == "" {
		if full, err := git("rev-parse", "--symbolic-full-name", o.Branch+"@{upstream}"); err == nil {
			r := remoteOf(full, remotes)
			if r == "" || slices.Contains(included, r) { // "" = tracks a local branch
				label, _ = git("rev-parse", "--abbrev-ref", o.Branch+"@{upstream}")
			}
		}
	}
	if label == "" {
		// origin comes first. Only look at other remotes if it's out of the picture.
		candidates := included
		if slices.Contains(included, "origin") {
			candidates = []string{"origin"}
		}
		for _, r := range candidates {
			if d, err := git("rev-parse", "--verify", "--abbrev-ref", r+"/HEAD"); err == nil {
				label = d
				break
			}
		}
	}
	if label == "" {
		return "", "", fmt.Errorf("%s has no usable upstream and no remote has a known default branch; pass --from or --upstream", o.Branch)
	}
	sha, err := resolveCommit(label)
	if err != nil {
		return "", "", err
	}
	if base, err = git("merge-base", sha, "refs/heads/"+o.Branch); err != nil {
		return "", "", fmt.Errorf("no common ancestor of %s and %s", label, o.Branch)
	}
	return base, label, nil
}

// publishedOn returns the remote branches holding commits the plan would
// rewrite. Those can't be changed without a force-push.
func publishedOn(items []Item, tip string, included, remotes []string) ([]string, error) {
	out, err := git("for-each-ref", "--format=%(refname)", "refs/remotes")
	if err != nil {
		return nil, err
	}
	var in strings.Builder
	in.WriteString(tip + "\n")
	for _, ref := range strings.Fields(out) {
		if slices.Contains(included, remoteOf(ref, remotes)) {
			in.WriteString("^" + ref + "\n")
		}
	}
	out, err = gitIn(nil, in.String(), "rev-list", "--stdin")
	if err != nil {
		return nil, err
	}
	unpushed := map[string]bool{}
	for _, sha := range strings.Fields(out) {
		unpushed[sha] = true
	}
	for _, it := range items {
		if !it.Rewritten || unpushed[it.SHA] {
			continue
		}
		out, err := git("for-each-ref", "--contains", it.SHA, "--format=%(refname)", "refs/remotes")
		if err != nil {
			return nil, err
		}
		var on []string
		for _, ref := range strings.Fields(out) {
			if slices.Contains(included, remoteOf(ref, remotes)) && !strings.HasSuffix(ref, "/HEAD") {
				on = append(on, strings.TrimPrefix(ref, "refs/remotes/"))
			}
		}
		if len(on) == 0 {
			on = []string{"a remote"} // only reachable through a remote HEAD
		}
		return on, nil
	}
	return nil, nil
}

// Apply recreates the commits oldest first and moves the branch. It returns the
// new tip and the ref that still points at the old one.
func (p *Plan) Apply() (newTip, backup string, err error) {
	if p.Blocked {
		return "", "", errors.New("refusing to rewrite published commits")
	}
	newSHA := map[string]string{}
	for _, it := range p.Items {
		if !it.Rewritten {
			continue // keep the original object, signature included
		}
		parents := make([]string, len(it.Parents))
		for j, parent := range it.Parents {
			if n, ok := newSHA[parent]; ok {
				parent = n
			}
			parents[j] = parent
		}
		n, err := writeCommit(it.commit, parents, it.When, p.Sign)
		if err != nil {
			return "", "", err
		}
		newSHA[it.SHA] = n
	}
	newTip, ok := newSHA[p.Tip]
	if !ok {
		return "", "", errors.New("internal error: branch tip was not rewritten")
	}
	backup = "refs/officehours/backup/" + p.Branch
	if _, err := git("update-ref", backup, p.Tip); err != nil {
		return "", "", err
	}
	// Same final tree, so the index and working tree stay valid even if the
	// branch is checked out. Passing the old value makes this a compare-and-swap.
	if _, err := git("update-ref", "-m", "officehours: move commits into working hours", p.Ref, newTip, p.Tip); err != nil {
		return "", "", err
	}
	return newTip, backup, nil
}
