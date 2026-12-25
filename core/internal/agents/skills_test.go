package agents

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

func home(t *testing.T) string {
	t.Helper()
	path := t.TempDir()
	t.Setenv("HOME", path)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(path, "config"))
	return filepath.Join(path, ".claude", "skills", "rimokon")
}

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func check(t *testing.T, path string, want []byte) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("wrong contents of %s: %v", path, err)
	}
}

func TestAgentsUpdateAndRemove(t *testing.T) {
	path := home(t)
	old := []byte("an older release")
	put(t, filepath.Join(path, "SKILL.md"), old)
	put(t, filepath.Join(path, marker), stamp(old))
	c := inspect(path)
	if c.state != "out of date" {
		t.Fatal(c)
	}
	if _, err := change(path, c, "install"); err != nil {
		t.Fatal(err)
	}
	check(t, filepath.Join(path, "SKILL.md"), skill)
	if inspect(path).state != "current" {
		t.Fatal("upgrade did not refresh the marker")
	}
	if _, err := change(path, inspect(path), "remove"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 0 {
		t.Errorf("wanted no staging or backups: %v %v", entries, err)
	}
}

func TestAgentsAlwaysRecheckBeforeAChange(t *testing.T) {
	for _, action := range []string{"install", "remove"} {
		t.Run(action, func(t *testing.T) {
			path := home(t)
			file := filepath.Join(path, "SKILL.md")
			old := []byte("old managed version")
			put(t, file, old)
			put(t, filepath.Join(path, marker), stamp(old))
			first := inspect(path)
			put(t, file, []byte("the user's edit"))
			if _, err := change(path, first, action); err == nil || !strings.Contains(err.Error(), "changed") {
				t.Fatalf("missed concurrent edit: %v", err)
			}
			check(t, file, []byte("the user's edit"))
			check(t, filepath.Join(path, marker), stamp(old))
		})
	}
	path := home(t)
	first := inspect(path)
	put(t, filepath.Join(path, "SKILL.md"), []byte("somebody else installed it"))
	if _, err := change(path, first, "install"); err == nil {
		t.Fatal("claimed a raced path")
	}
	check(t, filepath.Join(path, "SKILL.md"), []byte("somebody else installed it"))
}

func TestAgentsLeaveUserFilesAlone(t *testing.T) {
	for _, kind := range []string{"dir link", "skill link", "marker link", "extra file", "unmarked", "identical", "fifo", "read only", "bad marker", "edited"} {
		t.Run(kind, func(t *testing.T) {
			path := home(t)
			file, mark := filepath.Join(path, "SKILL.md"), filepath.Join(path, marker)
			outside := filepath.Join(t.TempDir(), "SKILL.md")
			put(t, outside, skill)
			put(t, file, skill)
			put(t, mark, stamp(skill))
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "dir link":
				must(os.Rename(path, path+".old"))
				must(os.Symlink(path+".old", path))
			case "skill link", "marker link", "fifo":
				f := file
				if kind == "marker link" {
					f = mark
					put(t, outside, stamp(skill))
				}
				must(os.Remove(f))
				if kind == "fifo" {
					must(syscall.Mkfifo(f, 0600))
				} else {
					must(os.Symlink(outside, f))
				}
			case "extra file":
				put(t, filepath.Join(path, "README"), []byte("notes"))
			case "identical":
				must(os.Remove(mark))
			case "unmarked":
				must(os.Remove(mark))
				put(t, file, []byte("my skill"))
			case "read only":
				must(os.Chmod(file, 0400))
			case "bad marker":
				put(t, mark, []byte("unrecognized"))
			case "edited":
				put(t, file, []byte("my skill"))
			}
			before := inspect(path)
			for _, action := range []string{"install", "remove"} {
				if _, err := change(path, before, action); err == nil {
					t.Errorf("%s should leave %s alone", action, kind)
				}
			}
			if _, err := os.Lstat(path); err != nil {
				t.Fatal(err)
			}
			if kind == "marker link" {
				check(t, outside, stamp(skill))
			} else {
				check(t, outside, skill)
			}
			if kind == "identical" {
				if _, err := os.Stat(mark); !os.IsNotExist(err) {
					t.Error("claimed a manual copy")
				}
			}
			if kind == "extra file" {
				check(t, filepath.Join(path, "README"), []byte("notes"))
			}
		})
	}
}

func TestAgentsSharedDiscovery(t *testing.T) {
	home(t)
	for _, dev := range []string{".codex", ".gemini", "config/opencode", ".agents/skills"} {
		place := filepath.Join(os.Getenv("HOME"), dev)
		if err := os.MkdirAll(place, 0700); err != nil {
			t.Fatal(err)
		}
		got, err := Targets(nil)
		if err != nil || len(got) != 1 || got[0].Name != Shared || got[0].Folder != filepath.Join(os.Getenv("HOME"), ".agents", "skills") {
			t.Errorf("found by %s: %v %v", dev, got, err)
		}
		if err := os.RemoveAll(place); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentsLocalWarningAndLegacyCopy(t *testing.T) {
	path := home(t)
	put(t, filepath.Join(filepath.Dir(path), "beam", "SKILL.md"), []byte("manual"))
	if oldBeam(path) {
		t.Fatal("user skill misidentified as ours")
	}
	n := fmt.Sprintf("%x", sha256.Sum256([]byte("manual")))
	oldSkill[n] = true
	t.Cleanup(func() { delete(oldSkill, n) })
	if !oldBeam(path) {
		t.Fatal("missed an old Beam skill")
	}
}

func TestAgentsNoConfigWritesDuringStatus(t *testing.T) {
	dir := home(t)
	root := filepath.Dir(filepath.Dir(dir))
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	targets, err := Targets(nil)
	if err != nil {
		t.Fatal(err)
	}
	Skills(targets, "status", func(name, path, state string, err error) {
		if err != nil || state != "not installed" {
			t.Errorf("%s %s %s %v", name, path, state, err)
		}
	})
	if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
		t.Fatal("status created skills")
	}
}

func TestAgentsKeepNamedTargets(t *testing.T) {
	home(t)
	request := []string{"shared", "claude", "codex"}
	got, err := Targets(request)
	if err != nil || len(got) != 2 || request[0] != "shared" {
		t.Fatalf("request=%q targets=%v error=%v", request, got, err)
	}
}
