package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/shared/naming"
)

// oldFolder is one of Beam's folders that still has the old name: before, and now is what it
// would have. there: now is there too, and is another folder.
type oldFolder struct {
	what, before, now string
	there             bool
}

// oldFolders are the settings, state and cache folders under the old name, each by its own. One
// that only leads to the new one (MoveFolders leaves that) isn't old.
func oldFolders() (old []oldFolder) {
	for _, f := range []struct{ what, dir string }{{"settings", ConfigDir()}, {"state", StateDir()}, {"cache", CacheDir()}} {
		base := filepath.Dir(f.dir)
		o := oldFolder{what: f.what, before: filepath.Join(base, naming.Old), now: filepath.Join(base, naming.New)}
		o.there = naming.There(o.now)
		a, errA := os.Stat(o.before)
		b, errB := os.Stat(o.now)
		if !naming.There(o.before) || errA == nil && errB == nil && os.SameFile(a, b) {
			continue
		}
		old = append(old, o)
	}
	return old
}

// OldFolders says what's old of the folders, and what to do, for beam doctor.
func OldFolders() (said [][2]string) {
	for _, o := range oldFolders() {
		detail, fix := o.before+" still has the old name, and works", "rimokon settings move"
		if why := o.stays(); why != nil {
			detail, fix = why.Error(), o.instead()
		}
		said = append(said, [2]string{o.what + " folder: " + detail, fix})
	}
	return said
}

// stays is why the folder isn't moved, or nil.
func (o oldFolder) stays() error {
	if o.there {
		return fmt.Errorf("both %s and %s are there, and only the second is used", o.before, o.now)
	}
	link, to, err := ledOut(o.before)
	switch {
	case err != nil:
		return err
	case link == o.before:
		return fmt.Errorf("%s is a link to %s, so it isn't moved", link, to)
	case link != "":
		return fmt.Errorf("%s is a link to %s, so another tool looks after %s and it isn't moved", link, to, o.before)
	}
	return nil
}

// instead is what to do with a folder that stays.
func (o oldFolder) instead() string {
	if o.there {
		return "copy what you still need from " + o.before + " to " + o.now + ", then remove " + o.before
	}
	return "in your dotfiles (home-manager, stow), make it " + o.now + " in place of " + o.before + "; until then the old one is used"
}

// ledOut is the first link that leads out of the folder dir (dir itself may be one), and where
// to; "" when none does.
func ledOut(dir string) (link, to string, err error) {
	if isLink(dir) {
		return dir, resolve(dir), nil
	}
	root := resolve(dir)
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.Type()&fs.ModeSymlink == 0 {
			return err
		}
		if at := resolve(path); at != root && !strings.HasPrefix(at, root+string(filepath.Separator)) {
			link, to = path, at
			return fs.SkipAll
		}
		return nil
	})
	return link, to, err
}

// move gives the folder its new name and leaves the old one as a link to it, in one step where
// the file system can: the new name is made a link to itself first, which naming.There takes
// for nothing, and the two are swapped. Elsewhere there's a moment with no old name.
func (o oldFolder) move() (moved bool, err error) {
	if isLink(o.now) { // left by one that was stopped before the swap: stays let no other through
		if err := os.Remove(o.now); err != nil {
			return false, err
		}
	}
	if err := os.Symlink(naming.New, o.now); err != nil {
		return false, err
	}
	if exchange(o.before, o.now) == nil {
		return true, nil
	}
	if err := os.Remove(o.now); err != nil {
		return false, err
	}
	if err := rename(o.before, o.now); err != nil {
		return false, err
	}
	if err := os.Symlink(naming.New, o.before); errors.Is(err, fs.ErrExist) {
		return true, fmt.Errorf("a Beam that was running has made %s again: stop it, then remove that folder", o.before)
	} else if err != nil {
		return true, fmt.Errorf("moved, but %s couldn't be left as a link: %w", o.before, err)
	}
	return true, nil
}

// MoveFolders gives the settings, state and cache folders their new name, saying so on out. A
// folder keeps its files and who may read them. The old name is left as a link to the new one:
// a program of before the rename, or one started by an older Beam, goes on finding the same
// files and the same locks, rather than making a folder of its own. It holds the settings lock,
// so no change to the settings is half made. Each folder is moved in one step, so after an
// interruption the rest can be moved by running it again. What it couldn't move is in left.
func MoveFolders(out io.Writer) (left []error, err error) {
	old := oldFolders()
	if len(old) == 0 {
		fmt.Fprintln(out, "nothing to move: no folder has the old name")
		return nil, nil
	}
	unlock, err := lockSettings()
	if err != nil {
		return nil, err
	}
	defer unlock()
	for _, o := range oldFolders() { // as it is now that nobody changes it
		if why := o.stays(); why != nil {
			left = append(left, fmt.Errorf("%w; %s", why, o.instead()))
			continue
		}
		moved, err := o.move()
		if moved {
			fmt.Fprintf(out, "moved %s to %s\n", o.before, o.now)
		}
		if err != nil {
			left = append(left, err)
		}
	}
	return left, nil
}
