//go:build linux || darwin

package frontend

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// The Mac app reads the caster's lines by names that no compiler checks: it asked for "error", and the
// reason a cast failed is in "message" (#903). Its own test runs on a Mac; here each name it reads has
// to be in the lines that internal/caster keeps as the caster writes them.
func TestMacAppReadsWhatTheCasterWrites(t *testing.T) {
	names := map[string]bool{}
	var add func(v any)
	add = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for name, inside := range v {
				names[name] = true
				add(inside)
			}
		case []any:
			for _, inside := range v {
				add(inside)
			}
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(read(t, "core", "internal", "caster", "testdata", "watch-lines.jsonl")), "\n") {
		var state any
		if err := json.Unmarshal([]byte(line), &state); err != nil {
			t.Fatal(err)
		}
		add(state)
	}
	source := read(t, "macos", "Sources", "Beam", "CastState.swift")
	fields := regexp.MustCompile(`enum Fields: String, CodingKey \{\s*case ([a-z, ]+)\n`).FindStringSubmatch(source)
	if fields == nil {
		t.Fatal("no field names in CastState.swift")
	}
	asked := strings.Split(fields[1], ", ")
	for _, name := range asked {
		if !names[name] {
			t.Errorf("the Mac app reads %q, which the caster doesn't write", name)
		}
	}
	if !strings.Contains(fields[1], "message") {
		t.Errorf("the Mac app doesn't read the message: %q", asked)
	}
}

// The window shows what the line says, and a line doesn't wipe why something asked for there didn't
// work: they come every second while a video plays.
func TestMacAppShowsWhyACastFailed(t *testing.T) {
	caster := read(t, "macos", "Sources", "Beam", "Caster.swift")
	_, take, ok := strings.Cut(caster, "private func take(_ line: String) {")
	if !ok {
		t.Fatal("nothing takes the caster's lines")
	}
	take, _, _ = strings.Cut(take, "\n    }\n")
	if !strings.Contains(take, "CastState(line: line)") {
		t.Error("the caster's lines aren't read by CastState, which has the tests")
	}
	if strings.Count(take, "error = ") != 1 || !strings.Contains(take, `if now.begins(after: status.state) { error = "" }`) {
		t.Errorf("a line may only wipe the app's own error as another cast begins:%s", take)
	}
	view := read(t, "macos", "Sources", "Beam", "CastView.swift")
	for _, want := range []string{"Text(caster.status.line)", "Text(tv.line)"} {
		if !strings.Contains(view, want) {
			t.Errorf("the cast window has no %s", want)
		}
	}
}
