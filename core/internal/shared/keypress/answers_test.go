package keypress

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// said collects what a pipe answers.
type said chan string

func (s said) Write(b []byte) (int, error) { s <- string(b); return len(b), nil }

func (s said) next(t *testing.T) string {
	t.Helper()
	select {
	case line := <-s:
		return line
	case <-time.After(20 * time.Second):
		t.Fatal("no answer")
		return ""
	}
}

func asking(t *testing.T, in string) (<-chan Line, said) {
	t.Helper()
	p, out := New(func(string) {}), make(said, 10)
	p.AnswerTo(out)
	lines, stop := p.Lines(strings.NewReader(in))
	t.Cleanup(stop)
	return lines, out
}

func TestANumberedLineIsAnswered(t *testing.T) {
	t.Setenv("BEAM_TEST_KEY_WAIT", "60")
	lines, out := asking(t, "@7:0 key UP\n@8:0 text @9:1 hi\n@10:0 key X\n@11:0 key Y\nkey DOWN\n")
	for _, c := range []struct {
		text, answer string
		err          error
	}{
		{"key UP\n", `{"id": 7, "sent": true}`, nil},
		{"text @9:1 hi\n", `{"id": 8, "sent": false}`, ErrLost},
		{"key X\n", `{"id": 10, "sent": false}`, ErrLate},
		{"key Y\n", `{"id": 11, "sent": false, "why": "no key called \"Y\""}`, errors.New(`no key called "Y"`)},
	} {
		l := <-lines
		if l.Text != c.text {
			t.Errorf("the line is %q, want %q", l.Text, c.text)
		}
		l.Answer(t.Context(), c.err)
		l.Answer(t.Context(), nil) // only the first counts
		if got := out.next(t); got != c.answer+"\n" {
			t.Errorf("answered %q, want %q", got, c.answer)
		}
	}
	l := <-lines
	l.Answer(t.Context(), nil)
	if len(out) != 0 {
		t.Errorf("a line that nobody numbered is answered: %q", <-out)
	}
}

// How long a press waited before it was given to the pipe counts, and it's answered as soon as it's too
// late, whatever the pipe is doing. One that waited for Rimokon itself may take as long as one that
// waited for a connection.
func TestANumberedPressIsAsOldAsItSays(t *testing.T) {
	t.Setenv("BEAM_TEST_KEY_WAIT", "")
	lines, out := asking(t, "@1:1500 key UP\n@2:1500:open key DOWN\n@3:5000 text hi\n@4:9000:open key LEFT\n")
	got := []string{out.next(t), out.next(t)}
	slices.Sort(got)
	if want := []string{`{"id": 1, "sent": false}` + "\n", `{"id": 4, "sent": false}` + "\n"}; !slices.Equal(got, want) {
		t.Errorf("answered %q", got)
	}
	for _, want := range []error{ErrLate, nil, nil, ErrLate} {
		l := <-lines
		if err := Go(l.In(context.Background())); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", l.Text, err, want)
		}
	}
}

func TestALineThatIsNotNumberedRightIsNoCommand(t *testing.T) {
	for _, in := range []string{"@key UP\n", "@7 key UP\n", "@7:x key UP\n", "@x:7 key UP\n", "@7:-5 key UP\n", "@7:0:shut key UP\n", "@7:0\n"} {
		lines, _ := asking(t, in)
		if l := <-lines; l.Text != in || l.Press != nil {
			t.Errorf("%q is taken for %q", in, l.Text)
		}
	}
}
