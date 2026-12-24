package main

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"time"
)

const excludeKey = "officehours.excludeRemote"

// Options is everything the user can choose, on the command line or in the
// interactive mode.
type Options struct {
	Branch      string
	From        string
	Upstream    string
	Exclude     []string // remotes that don't count as published
	NoFetch     bool
	DryRun      bool
	Force       bool
	Interactive bool

	By       string
	Start    string
	End      string
	Days     string
	TZ       string
	Holidays string
	MinGap   time.Duration
	MaxGap   time.Duration
	Sign     string
}

func defaultOptions() Options {
	return Options{
		By: "now", Start: "08:30", End: "18:00", Days: "mon-fri", TZ: "Local",
		Holidays: os.Getenv("OFFICEHOURS_HOLIDAYS"),
		MinGap:   6 * time.Minute, MaxGap: 27 * time.Minute, Sign: "auto",
	}
}

func parseFlags(args []string) (Options, error) {
	o := defaultOptions()
	fs := flag.NewFlagSet("officehours", flag.ContinueOnError)
	fs.BoolVar(&o.Interactive, "i", false, "interactive: preview the plan and change any option before applying")
	fs.BoolVar(&o.Interactive, "interactive", false, "same as -i")
	fs.StringVar(&o.From, "from", "", "first commit to redate (inclusive; short or long hash, or any revision), ignoring remotes")
	fs.Func("exclude-remote", "treat this remote as if it didn't exist (repeatable; adds to git config "+excludeKey+")", func(v string) error {
		o.Exclude = append(o.Exclude, v)
		return nil
	})
	fs.StringVar(&o.Upstream, "upstream", "", "base to compare against (default: branch@{upstream}, else origin/HEAD)")
	fs.BoolVar(&o.NoFetch, "no-fetch", false, "don't git fetch before resolving the upstream")
	fs.BoolVar(&o.DryRun, "n", false, "dry run: print the plan, change nothing")
	fs.BoolVar(&o.Force, "force", false, "rewrite even if commits are already on a remote (you will need to force-push)")
	fs.StringVar(&o.Sign, "sign", o.Sign, "sign rewritten commits: auto (follow commit.gpgsign), always, never")
	fs.StringVar(&o.By, "by", o.By, "every commit is dated before this: now, HH:MM, or 'YYYY-MM-DD HH:MM' (when you'll push)")
	fs.StringVar(&o.Start, "start", o.Start, "working hours start (HH:MM)")
	fs.StringVar(&o.End, "end", o.End, "working hours end (HH:MM)")
	fs.StringVar(&o.Days, "days", o.Days, "working days, e.g. mon-fri or mon-thu,sat")
	fs.StringVar(&o.TZ, "tz", o.TZ, "time zone for working hours, e.g. Europe/Zurich")
	fs.StringVar(&o.Holidays, "holidays", o.Holidays, "comma-separated YYYY-MM-DD days off (default $OFFICEHOURS_HOLIDAYS)")
	fs.DurationVar(&o.MinGap, "min-gap", o.MinGap, "minimum spacing between moved commits")
	fs.DurationVar(&o.MaxGap, "max-gap", o.MaxGap, "maximum spacing between moved commits")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: officehours [flags] [branch]\n\nRedates unpushed commits on branch (default: current) into working hours,\nall before --by. Commits already inside working hours are left alone.\n\nflags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 1 {
		return o, fmt.Errorf("unexpected arguments after branch %q: %s (flags go before the branch)", fs.Arg(0), strings.Join(fs.Args()[1:], " "))
	}
	o.Branch = fs.Arg(0)
	return o, nil
}

// resolve fills in what depends on the repository: the current branch and the
// remotes excluded through git config.
func (o *Options) resolve(remotes []string) error {
	if o.Branch == "" {
		b, err := git("symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil {
			return errors.New("HEAD is detached; pass a branch")
		}
		o.Branch = b
	}
	// A typo on the command line should be loud. Config may be global and name
	// remotes that only exist in other repositories.
	for _, r := range o.Exclude {
		if !slices.Contains(remotes, r) {
			return fmt.Errorf("--exclude-remote: no remote %q (have: %s)", r, strings.Join(remotes, ", "))
		}
	}
	configured, _ := git("config", "--get-all", excludeKey)
	for _, r := range strings.Split(configured, "\n") {
		if slices.Contains(remotes, r) && !slices.Contains(o.Exclude, r) {
			o.Exclude = append(o.Exclude, r)
		}
	}
	return nil
}

// included returns the remotes that count as published.
func (o Options) included(remotes []string) []string {
	var in []string
	for _, r := range remotes {
		if !slices.Contains(o.Exclude, r) {
			in = append(in, r)
		}
	}
	return in
}

func (o Options) schedule(seed uint64) (*Schedule, error) {
	s := &Schedule{MinGap: o.MinGap, MaxGap: o.MaxGap, rng: rand.New(rand.NewPCG(seed, 0x0ff1ce))}
	var err error
	if s.Loc, err = time.LoadLocation(o.TZ); err != nil {
		return nil, err
	}
	if s.Start, err = parseClock(o.Start); err != nil {
		return nil, err
	}
	if s.End, err = parseClock(o.End); err != nil {
		return nil, err
	}
	if s.Days, err = parseDays(o.Days); err != nil {
		return nil, err
	}
	if s.Holidays, err = parseHolidays(o.Holidays); err != nil {
		return nil, err
	}
	if s.MinGap < time.Second || s.MaxGap < s.MinGap || s.End <= s.Start || s.MaxGap >= s.End-s.Start {
		return nil, errors.New("working hours must be non-empty and longer than --max-gap; --max-gap must be >= --min-gap; --min-gap must be at least 1s")
	}
	return s, nil
}

// commandLine is the non-interactive equivalent of o.
func (o Options) commandLine() string {
	d := defaultOptions()
	args := []string{"officehours"}
	str := func(name, v, def string) {
		if v != def {
			args = append(args, name, shellQuote(v))
		}
	}
	str("--from", o.From, d.From)
	str("--upstream", o.Upstream, d.Upstream)
	for _, r := range o.Exclude {
		str("--exclude-remote", r, "")
	}
	if o.Force {
		args = append(args, "--force")
	}
	str("--by", o.By, d.By)
	str("--start", o.Start, d.Start)
	str("--end", o.End, d.End)
	str("--days", o.Days, d.Days)
	str("--tz", o.TZ, d.TZ)
	str("--holidays", o.Holidays, d.Holidays)
	str("--min-gap", o.MinGap.String(), d.MinGap.String())
	str("--max-gap", o.MaxGap.String(), d.MaxGap.String())
	str("--sign", o.Sign, d.Sign)
	return strings.Join(append(args, shellQuote(o.Branch)), " ")
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:,@+=") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
