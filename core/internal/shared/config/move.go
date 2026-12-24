package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// oldFolder is one of Beam's folders that still has the old name: before, and now is what it
// would have. there: now is in use too, and is another folder.
type oldFolder struct {
	what, before, now string
	there             bool
}

// folders are the settings, state and cache folders, by both names, whatever is there. Those in
// the same place (XDG_STATE_HOME may be XDG_CONFIG_HOME's folder) are one, by the first's name.
func folders() (all []oldFolder) {
	for _, f := range []struct{ what, dir string }{{"settings", ConfigDir()}, {"state", StateDir()}, {"cache", CacheDir()}} {
		base := filepath.Dir(f.dir)
		if slices.ContainsFunc(all, func(o oldFolder) bool { return naming.Same(filepath.Dir(o.now), base) }) {
			continue
		}
		all = append(all, oldFolder{what: f.what, before: filepath.Join(base, naming.Old), now: filepath.Join(base, naming.New)})
	}
	return all
}

// oldFolders are the settings, state and cache folders under the old name, each by its own. One
// that only leads to the new one (MoveFolders leaves that) isn't old.
func oldFolders() (old []oldFolder) {
	for _, o := range folders() {
		if naming.There(o.before) && !naming.Same(o.before, o.now) {
			o.there = naming.InUse(o.now)
			old = append(old, o)
		}
	}
	return old
}

// unlinked are the folders with the new name whose old one is missing: a move that couldn't
// swap them was stopped before it made the link (or there never was an old one).
func unlinked() (moved []oldFolder) {
	for _, o := range folders() {
		if naming.There(o.now) && !naming.There(o.before) {
			moved = append(moved, o)
		}
	}
	return moved
}

// OldFolders says what is old of the folders, and what to do, for rimokon doctor.
func OldFolders() (said [][2]string) {
	for _, o := range oldFolders() {
		detail, fix := o.before+" still has the old name, and works", naming.New+" settings move"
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
	// What's there is an empty folder, or the link of one that was stopped before the swap:
	// stays let no other through. Something put in the folder since then keeps it (rmdir)
	if isLink(o.now) && !naming.There(o.now) {
		err = os.Remove(o.now)
	} else if err = syscall.Rmdir(o.now); errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err == nil {
		err = os.Symlink(naming.New, o.now)
	}
	if o.there = naming.InUse(o.now); err != nil && o.there {
		return false, o.stays()
	} else if err != nil {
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
	return true, o.link()
}

// link leaves the old name as a link to the new one.
func (o oldFolder) link() error {
	if err := os.Symlink(naming.New, o.before); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("a Beam that was running has made %s again: stop it, then remove that folder", o.before)
	} else if err != nil {
		return fmt.Errorf("%s has the new name, but %s couldn't be left as a link: %w", o.now, o.before, err)
	}
	return nil
}

// FoldersToMove says whether MoveFolders has anything to do.
func FoldersToMove() bool { return len(unlinked()) > 0 || len(oldFolders()) > 0 }

// MoveFolders gives the settings, state and cache folders their new name, saying so on out. A
// folder keeps its files and who may read them. The old name is left as a link to the new one:
// a program of before the rename, or one started by an older Beam, goes on finding the same
// files and the same locks, rather than making a folder of its own. It holds the settings lock,
// so no change to the settings is half made. Each folder is moved in one step, so after an
// interruption the rest can be moved by running it again, which also makes a link that's
// missing. What it couldn't do is in left. It's for when there's something to do (FoldersToMove):
// the lock is in the state folder, which it makes if there's none.
func MoveFolders(out io.Writer) (left []error, err error) {
	// A worker can itself write settings. Take its lock first and keep it
	// through the gap on filesystems without an atomic exchange.
	release, err := runtime.LockExistingDir(filepath.Join(StateDir(), "schedule"))
	switch {
	case err == nil:
		defer release()
	case errors.Is(err, runtime.ErrBusy):
		return nil, errors.New("a scheduled command is running, try again in two minutes")
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	moved := unlinked() // before the settings lock, which makes a state folder when there's none
	unlock, err := lockSettings()
	if err != nil {
		return nil, err
	}
	defer unlock()
	for _, o := range moved {
		if err := o.link(); err != nil {
			left = append(left, err)
			continue
		}
		fmt.Fprintf(out, "%s already has the new name; %s is a link to it now\n", o.now, o.before)
	}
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
