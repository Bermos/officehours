package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// git runs a git command and returns its output without trailing newlines.
func git(args ...string) (string, error) {
	out, err := gitIn(nil, "", args...)
	return strings.TrimRight(out, "\n"), err
}

// gitIn runs a git command with extra environment and stdin, returning its
// output byte for byte.
func gitIn(env []string, stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// ident is an author/committer line: "Name <email> 1700000000 +0100".
type ident struct {
	Name, Email string
	When        time.Time
}

func parseIdent(v string) (ident, error) {
	lt := strings.LastIndex(v, " <")
	gt := strings.LastIndex(v, "> ")
	if lt < 0 || gt < lt {
		return ident{}, fmt.Errorf("bad ident %q", v)
	}
	fields := strings.Fields(v[gt+2:])
	if len(fields) != 2 {
		return ident{}, fmt.Errorf("bad ident date %q", v)
	}
	sec, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return ident{}, err
	}
	return ident{Name: v[:lt], Email: v[lt+2 : gt], When: time.Unix(sec, 0)}, nil
}

// commit is the subset of a raw commit object we need to recreate it.
type commit struct {
	SHA       string
	Tree      string
	Parents   []string
	Author    ident
	Committer ident
	Encoding  string // message encoding, empty for UTF-8
	Signed    bool
	Message   string // verbatim, byte for byte
}

func (c commit) Subject() string {
	s, _, _ := strings.Cut(c.Message, "\n")
	return s
}

func parseCommit(sha, raw string) (commit, error) {
	header, msg, _ := strings.Cut(raw, "\n\n")
	c := commit{SHA: sha, Message: msg}
	var err error
	for _, line := range strings.Split(header, "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			c.Tree = val
		case "parent":
			c.Parents = append(c.Parents, val)
		case "author":
			if c.Author, err = parseIdent(val); err != nil {
				return c, err
			}
		case "committer":
			if c.Committer, err = parseIdent(val); err != nil {
				return c, err
			}
		case "encoding":
			c.Encoding = val
		case "gpgsig", "gpgsig-sha256":
			c.Signed = true
		}
	}
	return c, nil
}

// readCommits loads many commits with a single git process.
func readCommits(shas []string) ([]commit, error) {
	if len(shas) == 0 {
		return nil, nil
	}
	out, err := gitIn(nil, strings.Join(shas, "\n")+"\n", "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	commits := make([]commit, 0, len(shas))
	for _, sha := range shas {
		// Each entry is "<sha> commit <size>\n<contents>\n".
		head, rest, _ := strings.Cut(out, "\n")
		f := strings.Fields(head)
		if len(f) != 3 || f[1] != "commit" {
			return nil, fmt.Errorf("cannot read commit %s: %s", sha, head)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size >= len(rest) {
			return nil, fmt.Errorf("cannot read commit %s: truncated output", sha)
		}
		c, err := parseCommit(sha, rest[:size])
		if err != nil {
			return nil, fmt.Errorf("commit %s: %w", sha, err)
		}
		commits = append(commits, c)
		out = rest[size+1:]
	}
	return commits, nil
}

// writeCommit creates a copy of c with new parents and both dates set to when.
func writeCommit(c commit, parents []string, when time.Time, sign bool) (string, error) {
	date := when.Format("2006-01-02T15:04:05-0700")
	env := []string{
		"GIT_AUTHOR_NAME=" + c.Author.Name,
		"GIT_AUTHOR_EMAIL=" + c.Author.Email,
		"GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_NAME=" + c.Committer.Name,
		"GIT_COMMITTER_EMAIL=" + c.Committer.Email,
		"GIT_COMMITTER_DATE=" + date,
	}
	enc := c.Encoding
	if enc == "" {
		enc = "UTF-8"
	}
	args := []string{"-c", "i18n.commitEncoding=" + enc, "commit-tree", c.Tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	if sign {
		args = append(args, "-S")
	}
	// commit-tree takes the message from stdin verbatim (no cleanup).
	out, err := gitIn(env, c.Message, args...)
	return strings.TrimSpace(out), err
}

func configBool(key string) bool {
	v, err := git("config", "--type=bool", "--get", key)
	return err == nil && v == "true"
}

// listRemotes returns the configured remotes, origin first.
func listRemotes() ([]string, error) {
	out, err := git("remote")
	if err != nil {
		return nil, err
	}
	var remotes []string
	for _, r := range strings.Fields(out) {
		if r == "origin" {
			remotes = append([]string{r}, remotes...)
		} else {
			remotes = append(remotes, r)
		}
	}
	return remotes, nil
}

// remoteOf returns the remote a refs/remotes/... ref belongs to. Remote names
// may contain slashes, so the longest match wins.
func remoteOf(ref string, remotes []string) string {
	best := ""
	for _, r := range remotes {
		if strings.HasPrefix(ref, "refs/remotes/"+r+"/") && len(r) > len(best) {
			best = r
		}
	}
	return best
}

func fetchRemotes(remotes []string) {
	for _, r := range remotes {
		fmt.Fprintf(os.Stderr, "fetching %s...\n", r)
		if _, err := git("fetch", "--quiet", r); err != nil {
			fmt.Fprintf(os.Stderr, "warning: fetch failed, using local refs: %v\n", err)
		}
	}
}
