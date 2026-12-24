package main

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Only the terminal's own 16 colours, so it fits light and dark themes.
var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Magenta)
	boldStyle   = lipgloss.NewStyle().Bold(true)
	dimStyle    = lipgloss.NewStyle().Faint(true)
	shaStyle    = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	oldStyle    = lipgloss.NewStyle().Foreground(lipgloss.Red)
	newStyle    = lipgloss.NewStyle().Foreground(lipgloss.Green)
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	errorStyle  = lipgloss.NewStyle().Foreground(lipgloss.Red)
	cursorStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Cyan)
)

const dateLayout = "Mon 02 Jan 15:04"

func (p *Plan) summary() string {
	if len(p.Items) == 0 {
		return fmt.Sprintf("%s has no commits %s, nothing to do", p.Branch, p.Range)
	}
	return fmt.Sprintf("%s: %d commit(s) %s, dating all before %s",
		p.Branch, len(p.Items), p.Range, p.Deadline.In(p.Loc).Format(dateLayout))
}

// rows renders one line per commit. Subjects are cut to subjectWidth.
func (p *Plan) rows(subjectWidth int) []string {
	rows := make([]string, 0, len(p.Items))
	for _, it := range p.Items {
		old, mark, when := dimStyle, "  ", dimStyle
		if it.Changed {
			mark, when = "->", newStyle
			if !it.InHours {
				old = oldStyle
			}
		}
		// Commit subjects are other people's bytes: no control sequences.
		subject := strings.Map(func(r rune) rune {
			if r < ' ' || r >= 0x7f && r < 0xa0 {
				return -1
			}
			return r
		}, it.Subject())
		subject = ansi.Truncate(subject, max(subjectWidth, 0), "…")
		if it.losesSignature(p.Sign) {
			subject += warnStyle.Render(" (drops signature)")
		}
		rows = append(rows, fmt.Sprintf("%s  %s %s %s  %s",
			shaStyle.Render(it.SHA[:9]), old.Render(it.Author.When.In(p.Loc).Format(dateLayout)),
			mark, when.Render(it.When.In(p.Loc).Format(dateLayout)), subject))
	}
	return rows
}

// notes are the things worth knowing before applying.
func (p *Plan) notes(now time.Time) []string {
	var notes []string
	on := strings.Join(p.Pushed, ", ")
	switch {
	case p.Blocked:
		notes = append(notes, errorStyle.Render("already on "+on+"; rewriting means a force-push (use --force if that's fine)"))
	case len(p.Pushed) > 0:
		notes = append(notes, warnStyle.Render("already on "+on+"; you will need to force-push"))
	}
	for _, it := range p.Items {
		if it.losesSignature(p.Sign) {
			notes = append(notes, warnStyle.Render("signatures will be dropped; use --sign always to re-sign"))
			break
		}
	}
	if p.Changed > 0 && p.Deadline.After(now) {
		notes = append(notes, warnStyle.Render(fmt.Sprintf("commits are dated up to %s; don't push before then",
			p.Items[len(p.Items)-1].When.In(p.Loc).Format(dateLayout))))
	}
	return notes
}

func (p *Plan) print(now time.Time) {
	lipgloss.Println(boldStyle.Render(p.summary()))
	if len(p.Items) == 0 {
		return
	}
	fmt.Println()
	for _, r := range p.rows(50) {
		lipgloss.Println("  " + r)
	}
	fmt.Println()
	for _, n := range p.notes(now) {
		lipgloss.Println(n)
	}
}
