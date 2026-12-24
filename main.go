// officehours moves your unpushed commits into normal working hours, all
// dated before the moment you're about to push.
//
//	officehours [flags] [branch]
//
// Typical use: at your desk in the morning, `officehours && git push`.
// Use `officehours -i` to preview the result and change options first.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"
	_ "time/tzdata" // so --tz works on machines without a zone database

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

func main() {
	o, err := parseFlags(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err == nil {
		err = run(o)
	}
	if err != nil {
		lipgloss.Fprintln(os.Stderr, errorStyle.Render("officehours:"), err)
		os.Exit(1)
	}
}

func run(o Options) error {
	if o.Interactive && (!term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd())) {
		return errors.New("-i needs a terminal")
	}
	remotes, err := listRemotes()
	if err != nil {
		return err
	}
	if err := o.resolve(remotes); err != nil {
		return err
	}
	// --from doesn't need remotes, so it works offline.
	if !o.NoFetch && o.From == "" {
		fetchRemotes(toFetch(o, remotes))
	}

	var p *Plan
	if o.Interactive {
		if p, o, err = interactive(o, remotes); err != nil {
			return err
		}
		if p == nil {
			fmt.Println("nothing changed")
			return nil
		}
	} else if p, err = buildPlan(o, remotes, uint64(time.Now().UnixNano()), time.Now()); err != nil {
		return err
	}

	p.print(time.Now())
	switch {
	case len(p.Items) == 0:
		return nil
	case p.Changed == 0:
		fmt.Println("nothing to move")
		return nil
	case p.Blocked:
		return errors.New("nothing changed")
	case o.DryRun:
		fmt.Println("dry run, nothing changed")
		return nil
	}
	newTip, backup, err := p.Apply()
	if err != nil {
		return err
	}
	lipgloss.Printf("%s %s: %s -> %s\n", newStyle.Render("done"), p.Branch, p.Tip[:9], newTip[:9])
	lipgloss.Println(dimStyle.Render(fmt.Sprintf("undo: git update-ref %s %s", p.Ref, backup)))
	return nil
}

// toFetch picks the remotes worth updating: the one the branch is compared
// with, or all of them if the user is about to switch between them.
func toFetch(o Options, remotes []string) []string {
	included := o.included(remotes)
	if o.Interactive || len(included) == 0 {
		return included
	}
	tracked, _ := git("config", "branch."+o.Branch+".remote")
	for _, r := range included {
		if r == tracked {
			return []string{r}
		}
	}
	return included[:1] // origin, if there is one
}
