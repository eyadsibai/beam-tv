//go:build linux || darwin

package caster

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The test's copy of ffprobe, ffmpeg and yt-dlp. Each runs the test binary
// under its own name, reads its scratch home's plan and records the invocation.
const streamBytes = 200_000

var defaultProbe = json.RawMessage(`{"format":{"duration":"600.0","format_name":"mov,mp4,m4a,3gp,3g2,mj2"},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p","width":1280,"height":720,"avg_frame_rate":"25/1","r_frame_rate":"25/1","disposition":{"default":1}},{"index":1,"codec_type":"audio","codec_name":"aac","avg_frame_rate":"0/0","r_frame_rate":"0/0","disposition":{"default":1}}]}`)

type mediaPlan struct {
	Probe    map[string]json.RawMessage `json:"probe"`
	Link     json.RawMessage            `json:"link"`
	Filters  []string                   `json:"filters"`
	Encoders []string                   `json:"encoders"`
	Stream   struct {
		Bytes  *int     `json:"bytes"`
		Fails  []string `json:"fails"`
		Hold   bool     `json:"hold"`
		Breaks bool     `json:"breaks"` // it fails, once it has written that
		Pace   int      `json:"pace"`   // milliseconds between its 4 KB parts, as a conversion that runs in real time; 0 for all at once
	} `json:"stream"`
	Subs    string   `json:"subs"`
	Hold    []string `json:"hold"`
	NoPulse bool     `json:"no_pulse"` // an ffmpeg built without PulseAudio input
}

func mediaTool(name string) func([]string) int {
	return func(args []string) int {
		err := runMediaTool(filepath.Join(os.Getenv("HOME"), "tools"), name, args, os.Stdin, os.Stdout)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
}

func runMediaTool(dir, name string, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%s: no arguments", name)
	}
	run := map[string]any{"tool": name, "args": args, "pid": os.Getpid()}
	if name == "yt-dlp" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		run["stdin"] = string(b)
	}
	b, err := json.Marshal(run)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "runs"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	var plan mediaPlan
	b, err = os.ReadFile(filepath.Join(dir, "plan.json"))
	if err == nil {
		if err := json.Unmarshal(b, &plan); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if slices.Contains(plan.Hold, name) {
		if err := os.WriteFile(filepath.Join(dir, "held-"+name), nil, 0o600); err != nil {
			return err
		}
		for {
			if _, err := os.Stat(filepath.Join(dir, "go-"+name)); err == nil {
				break
			}
			if _, err := os.Stat(dir); err != nil {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	last := args[len(args)-1]
	switch name {
	case "ffprobe":
		answer := plan.Probe[filepath.Base(last)]
		if answer == nil {
			answer = defaultProbe
		}
		return mediaAnswer(stdout, answer)
	case "yt-dlp":
		answer := plan.Link
		if len(answer) == 0 || string(answer) == "null" || string(answer) == "{}" {
			answer = json.RawMessage(`{"fails":"ERROR: no plan for this link"}`)
		}
		return mediaAnswer(stdout, answer)
	case "ffmpeg":
		switch {
		case last == "demuxer=pulse":
			if plan.NoPulse {
				fmt.Fprintln(stdout, "Unknown format 'pulse'.")
			} else {
				fmt.Fprintln(stdout, "Demuxer pulse [Pulse audio input]:")
			}
		case last == "-filters":
			for _, name := range plan.Filters {
				fmt.Fprintf(stdout, " .S %s V->V\n", name)
			}
			return nil
		case last == "pipe:1":
			for _, bad := range plan.Stream.Fails {
				if slices.Contains(args, bad) {
					return fmt.Errorf("the encoder said no")
				}
			}
			n := streamBytes
			if plan.Stream.Bytes != nil {
				n = *plan.Stream.Bytes
			}
			if err := writeStream(pacedWriter(stdout, plan.Stream.Pace), n); err != nil {
				return err
			}
			if plan.Stream.Breaks {
				return fmt.Errorf("the source has gone")
			}
			for plan.Stream.Hold { // until killed or the home is removed
				if _, err := os.Stat(dir); err != nil {
					return nil
				}
				time.Sleep(10 * time.Millisecond)
			}
		case len(args) >= 2 && args[len(args)-2] == "null" && last == "-":
			i := slices.Index(args, "-c:v")
			if i < 0 || i+1 >= len(args) || !slices.Contains(plan.Encoders, args[i+1]) {
				return fmt.Errorf("no such encoder here")
			}
		default:
			if plan.Subs == "" {
				return fmt.Errorf("no subtitles")
			}
			return os.WriteFile(last, []byte(plan.Subs), 0o600)
		}
	default:
		return fmt.Errorf("unknown tool %q", name)
	}
	return nil
}

func mediaAnswer(out io.Writer, answer json.RawMessage) error {
	var o map[string]json.RawMessage
	if err := json.Unmarshal(answer, &o); err != nil {
		return err
	}
	if raw, fails := o["fails"]; fails {
		var why string
		if err := json.Unmarshal(raw, &why); err != nil {
			return err
		}
		return fmt.Errorf("%s", why)
	}
	_, err := fmt.Fprintln(out, string(answer))
	return err
}

// pacedWriter writes what it is given in 4 KB parts, ms milliseconds apart; w itself for 0.
func pacedWriter(w io.Writer, ms int) io.Writer {
	if ms <= 0 {
		return w
	}
	return writerFunc(func(b []byte) (int, error) {
		n := 0
		for len(b) > 0 {
			part := b[:min(len(b), 4<<10)]
			m, err := w.Write(part)
			if n += m; err != nil {
				return n, err
			}
			b = b[len(part):]
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
		return n, nil
	})
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// Each 16-byte line identifies its offset. A broken range or restart is visible
// even when the overall number of bytes is right.
func writeStream(out io.Writer, n int) error {
	var chunk []byte
	for at := 0; at < n; at += 16 {
		line := fmt.Appendf(nil, "%015d\n", at)
		chunk = append(chunk, line[:min(16, n-at)]...)
		if len(chunk) >= 64<<10 || at+16 >= n {
			if _, err := out.Write(chunk); err != nil {
				return err
			}
			chunk = chunk[:0]
		}
	}
	return nil
}

func (f *fixture) installMediaTools() {
	f.t.Helper()
	if err := os.MkdirAll(f.Path("tools"), 0o700); err != nil {
		f.t.Fatal(err)
	}
	for _, tool := range []string{"ffmpeg", "ffprobe", "yt-dlp"} {
		f.Install(tool)
	}
}

func (f *fixture) setPlan(changes object) {
	f.t.Helper()
	path := f.Path("tools", "plan.json")
	plan := make(object)
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &plan); err != nil {
			f.t.Fatal(err)
		}
	} else if !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	for k, v := range changes {
		plan[k] = v
	}
	b, err := json.Marshal(plan)
	if err != nil {
		f.t.Fatal(err)
	}
	// A daemon may still be consuming a plan, so publish it atomically.
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) video(name string, content []byte, probe object) string {
	f.t.Helper()
	path := f.Path("Videos", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if content == nil {
		content = []byte(strings.Repeat("the video "+name+"\n", 64))
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		f.t.Fatal(err)
	}
	if probe != nil {
		var plan struct {
			Probe object `json:"probe"`
		}
		if b, err := os.ReadFile(f.Path("tools", "plan.json")); err == nil {
			if err := json.Unmarshal(b, &plan); err != nil {
				f.t.Fatal(err)
			}
		} else if !os.IsNotExist(err) {
			f.t.Fatal(err)
		}
		if plan.Probe == nil {
			plan.Probe = make(object)
		}
		plan.Probe[filepath.Base(name)] = probe
		f.setPlan(object{"probe": plan.Probe})
	}
	return path
}

func (f *fixture) toolRuns(tool string) []object {
	f.t.Helper()
	b, err := os.ReadFile(f.Path("tools", "runs"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	// Concurrent appenders write one complete line at a time. Do not consider
	// an in-flight final record as a run until it has been written in full.
	lines := strings.Split(string(b), "\n")
	var runs []object
	for _, line := range lines[:len(lines)-1] {
		var row object
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			f.t.Fatal(err)
		}
		if tool == "" || row["tool"] == tool {
			runs = append(runs, row)
		}
	}
	return runs
}
