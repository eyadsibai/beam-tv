package web

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// What the page does by what's known of the TV's kind: whether its keys go through a pipe that stays
// open, whether it's asked for its apps, and where a YouTube link goes. (Which kinds do is cli's to say.)
func TestWhatAKindGets(t *testing.T) {
	for _, c := range []struct {
		Kind
		link string
	}{
		{Kind{Pipe: true}, "cast --stdin"}, {Kind{Apps: true}, "cast --stdin"},
		{Kind{YouTube: true}, "tv youtube --stdin"}, {Kind{}, "cast --stdin"},
	} {
		t.Run(fmt.Sprintf("%+v", c.Kind), func(t *testing.T) {
			f, b := newFake(t)
			b.About = func(kind string) Kind {
				if kind != "box" {
					t.Errorf("asked about the kind %q", kind)
				}
				return c.Kind
			}
			answering(t, b, "")
			var ran []string
			b.run1 = func(argv []string, limit time.Duration, in string) (bool, string) {
				if said := strings.Join(argv[1:], " "); !strings.Contains(said, "--json") {
					ran = append(ran, said)
				}
				return f.run(argv, limit, in)
			}
			f.set("living", "", listOf("living", "netflix", true))
			f.status = strings.Replace(f.status, `"backend": "lg"`, `"backend": "box"`, 1)
			if shown(t, b); f.asked > 0 != c.Apps {
				t.Errorf("asked for its apps: %v, want %v", f.asked > 0, c.Apps)
			}
			if got := pipes(b, "key UP"); got != c.Pipe {
				t.Errorf("a pipe: %v, want %v", got, c.Pipe)
			}
			b.Close()
			if _, err := b.link(object{"url": "https://youtu.be/abcdefghijk"}); err != nil || strings.Join(ran, "; ") != c.link {
				t.Errorf("a YouTube link ran %q (%v), want %q", ran, err, c.link)
			}
		})
	}
}

// Until the status has said which TV it is, a key is a command of its own: no pipe is opened, even
// where the kind that's meant with none has one.
func TestNoPipeWithoutAKind(t *testing.T) {
	_, b := newFake(t)
	answering(t, b, "")
	defer b.Close()
	b.About = func(string) Kind { return Kind{Pipe: true} }
	if pipes(b, "key UP") {
		t.Error("a pipe to a TV that nobody has named")
	}
}
