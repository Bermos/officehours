package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	optionsWidth = 38
	labelWidth   = 14
	wideLayout   = 104 // below this, one pane at a time
)

// field is one editable option. Without choices it is free text.
type field struct {
	section string // heading shown above the field, if any
	label   string
	help    string
	empty   string // shown when the value is empty
	choices []string
	get     func(*Options) string
	set     func(*Options, string) error
}

func textField(label, empty, help string, p func(*Options) *string) field {
	return field{label: label, empty: empty, help: help,
		get: func(o *Options) string { return *p(o) },
		set: func(o *Options, v string) error { *p(o) = strings.TrimSpace(v); return nil }}
}

func durationField(label, help string, p func(*Options) *time.Duration) field {
	return field{label: label, help: help,
		get: func(o *Options) string { return p(o).String() },
		set: func(o *Options, v string) error {
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil {
				return fmt.Errorf("bad duration %q, want e.g. 10m", v)
			}
			*p(o) = d
			return nil
		}}
}

func remoteField(remote string) field {
	return field{label: remote, help: "excluded: act as if this remote didn't exist", choices: []string{"included", "excluded"},
		get: func(o *Options) string {
			if slices.Contains(o.Exclude, remote) {
				return "excluded"
			}
			return "included"
		},
		set: func(o *Options, v string) error {
			// Build a new slice: Options copies share the backing array.
			var ex []string
			for _, r := range o.Exclude {
				if r != remote {
					ex = append(ex, r)
				}
			}
			if v == "excluded" {
				ex = append(ex, remote)
			}
			o.Exclude = ex
			return nil
		}}
}

func buildFields(remotes []string) []field {
	in := func(section string, fs ...field) []field {
		if len(fs) > 0 {
			fs[0].section = section
		}
		return fs
	}
	force := field{label: "force", help: "rewrite commits that are already on an included remote", choices: []string{"no", "yes"},
		get: func(o *Options) string {
			if o.Force {
				return "yes"
			}
			return "no"
		},
		set: func(o *Options, v string) error { o.Force = v == "yes"; return nil }}
	sign := textField("sign", "", "sign rewritten commits; auto follows commit.gpgsign", func(o *Options) *string { return &o.Sign })
	sign.choices = []string{"auto", "always", "never"}

	fields := in("Commits",
		textField("branch", "", "local branch to rewrite", func(o *Options) *string { return &o.Branch }),
		textField("from", "(unpushed)", "first commit to redate, inclusive; ignores remotes", func(o *Options) *string { return &o.From }),
		textField("upstream", "(auto)", "base to compare against, e.g. origin/main", func(o *Options) *string { return &o.Upstream }),
		force, sign)
	var rs []field
	for _, r := range remotes {
		rs = append(rs, remoteField(r))
	}
	fields = append(fields, in("Remotes", rs...)...)
	fields = append(fields, in("Working hours",
		textField("start", "", "HH:MM", func(o *Options) *string { return &o.Start }),
		textField("end", "", "HH:MM", func(o *Options) *string { return &o.End }),
		textField("days", "", "e.g. mon-fri or mon-thu,sat", func(o *Options) *string { return &o.Days }),
		textField("holidays", "(none)", "comma-separated YYYY-MM-DD", func(o *Options) *string { return &o.Holidays }),
		textField("time zone", "", "e.g. Europe/Zurich", func(o *Options) *string { return &o.TZ }))...)
	return append(fields, in("Placement",
		textField("by", "", "when you'll push: now, HH:MM or YYYY-MM-DD HH:MM", func(o *Options) *string { return &o.By }),
		durationField("min gap", "minimum spacing between moved commits", func(o *Options) *time.Duration { return &o.MinGap }),
		durationField("max gap", "maximum spacing between moved commits", func(o *Options) *time.Duration { return &o.MaxGap }))...)
}

type model struct {
	opts    Options
	remotes []string
	fields  []field
	seed    uint64

	plan    *Plan
	planErr error

	cursor      int
	editing     bool
	input       textinput.Model
	message     string // feedback on the last key press
	scroll      int    // first visible commit
	showPreview bool   // which pane a narrow terminal shows
	width       int
	height      int
	accepted    bool
}

func newModel(o Options, remotes []string, seed uint64) model {
	in := textinput.New()
	in.Prompt = ""
	in.SetWidth(optionsWidth - labelWidth - 4)
	m := model{opts: o, remotes: remotes, fields: buildFields(remotes), seed: seed, input: in,
		showPreview: true, width: 120, height: 32}
	m.replan()
	return m
}

// replan recomputes the preview. The seed stays the same, so changing one
// option doesn't shuffle everything else.
func (m *model) replan() {
	m.plan, m.planErr = buildPlan(m.opts, m.remotes, m.seed, time.Now())
	m.scrollBy(0)
}

func (m *model) scrollBy(n int) {
	limit := 0
	if m.plan != nil {
		limit = max(len(m.plan.Items)-m.previewRows(), 0)
	}
	m.scroll = min(max(m.scroll+n, 0), limit)
}

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		m.width, m.height = size.Width, size.Height
		m.scrollBy(0)
		return m, nil
	}
	key, isKey := msg.(tea.KeyPressMsg)
	if isKey && key.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.editing {
		return m.updateEditing(msg)
	}
	if !isKey {
		return m, nil
	}
	m.message = ""
	switch key.String() {
	case "q", "esc":
		return m, tea.Quit
	case "up", "k":
		m.cursor = (m.cursor + len(m.fields) - 1) % len(m.fields)
		m.showPreview = false
	case "down", "j":
		m.cursor = (m.cursor + 1) % len(m.fields)
		m.showPreview = false
	case "tab":
		m.showPreview = !m.showPreview
	case "pgdown", "ctrl+d":
		m.scrollBy(m.previewRows())
	case "pgup", "ctrl+u":
		m.scrollBy(-m.previewRows())
	case "enter", "space", "right", "l":
		return m.activate(1)
	case "left", "h":
		if m.fields[m.cursor].choices != nil {
			return m.activate(-1)
		}
	case "r":
		m.seed++
		m.replan()
		m.message = "picked new random times"
	case "a":
		if why := m.cannotApply(); why != "" {
			m.message = why
			return m, nil
		}
		m.accepted = true
		return m, tea.Quit
	}
	return m, nil
}

// activate steps a choice, or starts editing a text field.
func (m model) activate(step int) (tea.Model, tea.Cmd) {
	f := m.fields[m.cursor]
	m.showPreview = false
	if f.choices == nil {
		m.editing = true
		m.input.SetValue(f.get(&m.opts))
		m.input.CursorEnd()
		return m, m.input.Focus()
	}
	i := slices.Index(f.choices, f.get(&m.opts)) + step
	f.set(&m.opts, f.choices[(i+len(f.choices))%len(f.choices)])
	m.replan()
	return m, nil
}

func (m model) updateEditing(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "enter":
			if err := m.fields[m.cursor].set(&m.opts, m.input.Value()); err != nil {
				m.message = err.Error()
				return m, nil
			}
			m.replan()
			fallthrough
		case "esc":
			m.editing, m.message = false, ""
			m.input.Blur()
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m model) cannotApply() string {
	switch {
	case m.planErr != nil:
		return "fix the error first"
	case m.plan.Changed == 0:
		return "nothing to move"
	case m.plan.Blocked:
		return "commits are already pushed: set force, or exclude the remote"
	}
	return ""
}

func (m model) wide() bool { return m.width >= wideLayout }

// bodyHeight is what's left after title, blank lines, command and footer.
func (m model) bodyHeight() int { return max(m.height-6, 3) }

// previewRows leaves room for the summary, scroll hint and notes.
func (m model) previewRows() int {
	notes := 0
	if m.plan != nil {
		notes = len(m.plan.notes(time.Now()))
	}
	return max(m.bodyHeight()-4-2*notes, 1)
}

func (m model) View() tea.View {
	var body string
	h := m.bodyHeight()
	switch {
	case m.wide():
		body = lipgloss.JoinHorizontal(lipgloss.Top,
			pane(m.viewOptions(), optionsWidth, h),
			dimStyle.Render(strings.TrimSuffix(strings.Repeat("│ \n", h), "\n")),
			pane(m.viewPreview(m.width-optionsWidth-2), m.width-optionsWidth-2, h))
	case m.showPreview:
		body = pane(m.viewPreview(m.width), m.width, h)
	default:
		body = pane(m.viewOptions(), m.width, h)
	}

	title := titleStyle.Render("officehours")
	if m.opts.DryRun {
		title += warnStyle.Render("  dry run")
	}
	status := dimStyle.Render(m.fields[m.cursor].help)
	if m.message != "" {
		status = warnStyle.Render(m.message)
	}
	keys := "↑/↓ select · enter change · r reshuffle · pgup/pgdn scroll · a apply · q quit"
	if !m.wide() {
		keys = "↑/↓ select · enter change · tab view · r reshuffle · a apply · q quit"
	}
	if m.editing {
		keys = "enter save · esc cancel"
	}
	lines := []string{title, "", body, "",
		status, dimStyle.Render("$ " + m.opts.commandLine()), boldStyle.Render(keys)}
	for i, l := range lines {
		if i != 2 {
			lines[i] = ansi.Truncate(l, m.width, "…")
		}
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	v.WindowTitle = "officehours"
	return v
}

// pane cuts and pads content to exactly w by h cells.
func pane(lines []string, w, h int) string {
	out := make([]string, h)
	for i := range out {
		l := ""
		if i < len(lines) {
			l = ansi.Truncate(lines[i], w, "…")
		}
		out[i] = l + strings.Repeat(" ", max(w-ansi.StringWidth(l), 0))
	}
	return strings.Join(out, "\n")
}

func (m model) viewOptions() []string {
	var lines []string
	selected := 0
	for i, f := range m.fields {
		if f.section != "" {
			if i > 0 && m.height >= 32 {
				lines = append(lines, "")
			}
			lines = append(lines, boldStyle.Render(f.section))
		}
		label := ansi.Truncate(f.label, labelWidth-1, "…")
		label += strings.Repeat(" ", labelWidth-ansi.StringWidth(label))
		value := f.get(&m.opts)
		if value == "" {
			value = dimStyle.Render(f.empty)
		}
		if i == m.cursor {
			selected = len(lines)
			if m.editing {
				value = m.input.View()
			}
			lines = append(lines, cursorStyle.Render("> "+label)+value)
		} else {
			lines = append(lines, "  "+label+value)
		}
	}
	// Keep the selected line visible on short terminals.
	h := m.bodyHeight()
	if first := selected - h + 1; first > 0 {
		lines = lines[first:]
	}
	return lines
}

func (m model) viewPreview(width int) []string {
	if m.planErr != nil {
		return strings.Split(ansi.Wrap(errorStyle.Render(m.planErr.Error()), width, ""), "\n")
	}
	lines := []string{boldStyle.Render(m.plan.summary()), ""}
	if len(m.plan.Items) == 0 {
		return lines
	}
	rows := m.plan.rows(width - 50)
	end := min(m.scroll+m.previewRows(), len(rows))
	lines = append(lines, rows[m.scroll:end]...)
	if len(rows) > end-m.scroll {
		lines = append(lines, dimStyle.Render(fmt.Sprintf("%d-%d of %d", m.scroll+1, end, len(rows))))
	} else {
		lines = append(lines, "")
	}
	if m.plan.Changed == 0 {
		lines = append(lines, newStyle.Render("nothing to move"))
	}
	for _, n := range m.plan.notes(time.Now()) {
		lines = append(lines, strings.Split(ansi.Wrap(n, width, ""), "\n")...)
	}
	return lines
}

// interactive lets the user tweak o against a live preview. It returns the
// accepted plan, or nil if they quit. Applying happens after the UI is gone, so
// the result stays on screen and gpg can ask for a passphrase.
func interactive(o Options, remotes []string) (*Plan, Options, error) {
	final, err := tea.NewProgram(newModel(o, remotes, uint64(time.Now().UnixNano()))).Run()
	if err != nil {
		return nil, o, err
	}
	m := final.(model)
	if !m.accepted {
		return nil, m.opts, nil
	}
	return m.plan, m.opts, nil
}
