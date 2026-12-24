package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func press(m model, keys ...string) model {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg.Code = tea.KeyEnter
		case "esc":
			msg.Code = tea.KeyEscape
		default:
			msg.Code, msg.Text = []rune(k)[0], k
		}
		next, _ := m.Update(msg)
		m = next.(model)
	}
	return m
}

func (m model) at(label string) model {
	for i, f := range m.fields {
		if f.label == label {
			m.cursor = i
			return m
		}
	}
	panic("no field " + label)
}

func TestInteractive(t *testing.T) {
	newRepo(t)
	addRemote(t, "backup")
	commitAt(t, "one", saturday)
	commitAt(t, "two", saturday)
	g(t, "push", "-q", "backup", "main")
	m := newModel(testOptions(nil), []string{"origin", "backup"}, 1)

	if m = press(m, "a"); m.accepted || m.message == "" {
		t.Fatal("must not apply published commits")
	}
	if m = press(m.at("backup"), "enter"); m.plan.Blocked {
		t.Fatal("excluding the remote should unblock")
	}
	// Editing: typing shortcuts must land in the field, esc must discard.
	m = press(m.at("from"), "enter", "q", "a")
	if !m.editing || m.input.Value() != "qa" {
		t.Fatalf("input is %q", m.input.Value())
	}
	if m = press(m, "esc"); m.opts.From != "" {
		t.Fatal("esc must discard")
	}
	if m = press(m, "enter", "n", "o", "enter", "a"); m.planErr == nil || m.accepted {
		t.Fatal("a bad commit must show an error and block applying")
	}
	m.opts.From = ""
	m.input.Reset()
	m = press(m, "enter", "H", "E", "A", "D", "enter")
	if len(m.plan.Items) != 1 {
		t.Fatalf("got %d commits, err %v", len(m.plan.Items), m.planErr)
	}
	if want := "officehours --from HEAD --exclude-remote backup --tz UTC main"; m.opts.commandLine() != want {
		t.Errorf("command is %q, want %q", m.opts.commandLine(), want)
	}
	m = press(m.at("min gap"), "enter", "x", "enter")
	if !m.editing {
		t.Error("a bad duration must keep the field open")
	}
	if m = press(m, "esc", "a"); !m.accepted {
		t.Fatalf("not accepted: %s", m.message)
	}
}

func TestViewFitsTerminal(t *testing.T) {
	newRepo(t)
	for range 40 {
		commitAt(t, strings.Repeat("a long subject ", 10), saturday)
	}
	for _, size := range [][2]int{{160, 50}, {104, 24}, {80, 24}, {40, 12}} {
		m := newModel(testOptions(nil), []string{"origin"}, 1)
		next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = next.(model).at("max gap")
		for _, preview := range []bool{true, false} {
			m.showPreview = preview
			lines := strings.Split(m.View().Content, "\n")
			if len(lines) > size[1] {
				t.Errorf("%v: %d lines", size, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > size[0] {
					t.Errorf("%v: line is %d wide: %q", size, w, ansi.Strip(l))
				}
			}
		}
		if !strings.Contains(m.View().Content, "max gap") {
			t.Errorf("%v: selected option is not visible", size)
		}
	}
}
