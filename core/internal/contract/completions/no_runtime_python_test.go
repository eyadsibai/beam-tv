//go:build linux || darwin

package completions

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// test_locks.py checked no PEP 723 uv script headers remained under .local,
// and (when there were scripts) that locks matched them and versions had upper
// bounds. The last script was removed; an accidental new runtime script must
// still fail the no-Python release check, even in a source tarball.
func TestNoRuntimeUVScripts(t *testing.T) {
	root := contract.Repo()
	var files []string
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z", "--", ".local").Output(); err == nil {
		for _, name := range strings.Split(string(out), "\x00") {
			if name != "" {
				files = append(files, filepath.Join(root, name))
			}
		}
	}
	if len(files) == 0 {
		err := filepath.WalkDir(filepath.Join(root, ".local"), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "__pycache__" {
					return filepath.SkipDir
				}
				return nil
			}
			files = append(files, path)
			return nil
		})
		if !os.IsNotExist(err) {
			must(t, err)
		}
	}
	header := regexp.MustCompile(`(?m)^# /// script\r?$`)
	for _, path := range files {
		if filepath.Ext(path) == ".lock" {
			continue
		}
		st, err := os.Stat(path)
		if os.IsNotExist(err) { // an unbuilt compatibility symlink
			continue
		}
		must(t, err)
		if !st.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(path)
		must(t, err)
		if utf8.Valid(data) && header.Match(data) {
			t.Errorf("runtime UV script must stay retired: %s", path)
		}
	}
}
