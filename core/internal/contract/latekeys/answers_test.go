//go:build linux

package latekeys

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// Whoever numbers a pipe's lines (rimokon web does) is told what became of each: sent once the TV has
// it, and otherwise that it wasn't, as soon as it's too late.
func TestPipeAnswersNumberedLines(t *testing.T) {
	for _, kind := range []string{"lg", "androidtv", "cec"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			d := newTV(t, kind, false, kind != "cec")
			p := d.Start("tv", "pipe")
			d.ready(p)
			answer := func(line, want string) {
				t.Helper()
				id, _, _ := strings.Cut(line, ":")
				p.Write("@" + line + "\n")
				d.Until("the answer to "+line, func() bool { return strings.Contains(p.Out(), `{"id": `+id+`,`) })
				if !strings.Contains(p.Out(), `{"id": `+id+`, `+want+"}\n") {
					t.Errorf("%s: the pipe said %q", line, p.Out())
				}
			}
			for try, id := 0, "1"; try < 3; try++ { // (a slow computer may take a second over one)
				p.Write("@" + id + ":0 key UP\n")
				d.Until("an answer", func() bool { return strings.Contains(p.Out(), `{"id": `+id+`,`) })
				if strings.Contains(p.Out(), `{"id": `+id+`, "sent": true}`) {
					break
				}
				id += "1"
			}
			if got := d.got().keys; !slices.Equal(got, []string{"UP"}) {
				t.Errorf("the TV got %q", got)
			}
			answer("5:5000 key LEFT", `"sent": false`)
			answer("6:0 enter", `"sent": true`)
			if kind != "cec" {
				answer("7:9000 text hi", `"sent": true`)
				if d.got().text != "hi" {
					t.Errorf("typed %q", d.got().text)
				}
			}
			if got := d.got().keys; !slices.Equal(got, []string{"UP", "ENTER"}) {
				t.Errorf("the TV got %q", got)
			}
		})
	}
}

// The apps don't number theirs, so they're told nothing they don't know.
func TestPipeAnswersNobodyElse(t *testing.T) {
	for _, kind := range []string{"lg", "androidtv", "cec"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			d := newTV(t, kind, false, kind != "cec")
			p := d.Start("tv", "pipe")
			d.ready(p)
			d.pressUntil("UP", func() { p.Write("key UP\n") })
			p.Write("text hi\nkey NOSUCHKEY\n")
			d.hold(simkit.Both)
			p.Write("key LEFT\n")
			time.Sleep(3 * time.Second)
			d.release()
			if out := p.Out(); strings.Contains(out, `"sent"`) || strings.Contains(out, `"id"`) {
				t.Errorf("the pipe said %q", out)
			}
		})
	}
}

// While it connects too, and when it never does.
func TestPipeAnswersWhileItConnects(t *testing.T) {
	t.Parallel()
	d := newTV(t, "lg", false, false)
	d.hold(simkit.Both)
	p := d.Start("tv", "pipe")
	p.Write("@1:0 key UP\n")
	began := time.Now()
	d.Until("the answer", func() bool { return strings.Contains(p.Out(), `{"id": 1, "sent": false}`) })
	if took := time.Since(began); took < 2*time.Second {
		t.Errorf("given up after %v, though it was still connecting", took)
	}
	d.release()
	d.ready(p)
	d.pressUntil("HOME", func() { p.Write("key HOME\n") })
	if got := d.others("HOME"); len(got) > 0 {
		t.Errorf("the TV got %q", got)
	}
}
