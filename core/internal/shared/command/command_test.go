package command

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sh(t *testing.T, ctx context.Context, script, input string) (Result, error) {
	t.Helper()
	return Run(ctx, []string{"/bin/sh", "-c", script}, os.Environ(), input)
}

func TestRun(t *testing.T) {
	for _, c := range []struct {
		script, input string
		want          Result
	}{
		{"cat; echo no >&2; exit 3", "a link\n", Result{3, "a link\n", "no\n"}},
		{"cat", "", Result{0, "", ""}}, // nothing on stdin, and not the server's own
		{"kill -9 $$", "", Result{-9, "", ""}},
		{`printf 'a\377b'`, "", Result{0, "a\ufffdb", ""}},
		{"exit 0", strings.Repeat("x", 1<<20), Result{0, "", ""}}, // it doesn't read it
	} {
		if got, err := sh(t, context.Background(), c.script, c.input); err != nil || got != c.want {
			t.Errorf("%q: %+v, %v; want %+v", c.script, got, err, c.want)
		}
	}
	_, err := Run(context.Background(), []string{"/nowhere/beam"}, nil, "")
	if err == nil || Why(err) != "No such file or directory" {
		t.Errorf("a command that isn't there: %v", err)
	}
}

// A command that's no longer wanted ends with all it started, one that ignores TERM too, and one
// that's left behind by a command that ends at once.
func TestStopped(t *testing.T) {
	const busy = "while :; do echo . >>%; sleep 0.05; done"
	for name, script := range map[string]string{
		"its child": "(" + busy + ") & wait",
		"stubborn":  "trap '' TERM; (" + busy + ") & wait; wait",
		"left":      "(trap '' TERM; " + busy + ") >/dev/null 2>&1 & wait",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "alive")
			size := func() int64 {
				if st, err := os.Stat(file); err == nil {
					return st.Size()
				}
				return 0
			}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			go func() {
				defer stop()
				for began := time.Now(); size() == 0 && time.Since(began) < 10*time.Second; {
					time.Sleep(10 * time.Millisecond)
				}
			}()
			began := time.Now()
			if _, err := sh(t, ctx, strings.ReplaceAll(script, "%", file), ""); !errors.Is(err, context.Canceled) {
				t.Fatalf("%v", err)
			}
			if took := time.Since(began); took > 20*time.Second {
				t.Errorf("it took %s", took)
			}
			time.Sleep(200 * time.Millisecond)
			was := size()
			if was == 0 {
				t.Fatal("it never started")
			}
			time.Sleep(500 * time.Millisecond)
			if size() != was {
				t.Error("what it started still runs")
			}
		})
	}
}

// Something left running with the command's output open (a service it started) isn't waited for.
func TestOutputLeftOpen(t *testing.T) {
	began := time.Now()
	got, err := sh(t, context.Background(), "sleep 30 & echo done", "")
	if err != nil || got != (Result{0, "done\n", ""}) {
		t.Errorf("%+v, %v", got, err)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("it took %s", took)
	}
}
