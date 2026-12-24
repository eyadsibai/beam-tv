package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const (
	pluginsRoot = ".config/omarchy/plugins"
	marker      = ".installed-from"
)

type fileInventory struct {
	paths, plugins []string
}

func (f fileInventory) links(dev bool) []string {
	if dev {
		return f.paths
	}
	var paths []string
	for _, rel := range f.paths {
		if !strings.HasPrefix(rel, pluginsRoot+"/") {
			paths = append(paths, rel)
		}
	}
	return paths
}

const retiredCoreRel = ".local/bin/beam-core"
const rimokonRel = ".local/bin/rimokon"

// inventory uses exactly the checkout's tracked paths, or its files and links
// for an archive. The generated binary is part of either installation.
func (s *session) inventory(ctx context.Context) (fileInventory, error) {
	paths := []string{beamRel, rimokonRel}
	tracked := false
	if git, err := s.Commands.LookPath("git"); err == nil {
		var root bytes.Buffer
		err := s.exec(ctx, git, "", []string{"-C", s.Source, "rev-parse", "--show-toplevel"}, &root, io.Discard)
		if err == nil && strings.TrimRight(root.String(), "\n") == s.Source {
			var output bytes.Buffer
			if err := s.exec(ctx, git, "", []string{"-C", s.Source, "ls-files", "-z", "--", ".local", ".config"}, &output, s.Err); err != nil {
				return fileInventory{}, fmt.Errorf("list checkout files: %w", err)
			}
			for _, path := range strings.Split(output.String(), "\x00") {
				if path != "" {
					paths = append(paths, path)
				}
			}
			tracked = true
		}
	}
	if !tracked {
		for _, root := range []string{".local", ".config"} {
			start := s.source(root)
			err := filepath.WalkDir(start, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					if path == start && os.IsNotExist(err) {
						return nil
					}
					return err
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if path == s.source(capabilityDir) || path == s.source(beamRel+".new") {
					if entry.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if entry.IsDir() {
					if entry.Name() == "__pycache__" {
						return filepath.SkipDir
					}
					return nil
				}
				if !entry.Type().IsRegular() && entry.Type()&os.ModeSymlink == 0 {
					return nil
				}
				rel, err := filepath.Rel(s.Source, path)
				if err != nil {
					return err
				}
				rel = filepath.ToSlash(rel)
				if rel != beamRel && rel != beamRel+".new" {
					paths = append(paths, rel)
				}
				return nil
			})
			if err != nil {
				return fileInventory{}, err
			}
		}
	}
	paths = slices.DeleteFunc(paths, func(rel string) bool {
		// A user can place TMPDIR inside a checkout. Its running bootstrap
		// is a build artifact too, even in an archive's fallback inventory.
		// An archive extracted over an old checkout may still contain the retired link.
		return rel == retiredCoreRel || generatedInstallerOutput(rel) || (rel != beamRel && s.BuiltExecutable != "" && s.source(rel) == s.BuiltExecutable)
	})
	slices.Sort(paths)
	paths = slices.Compact(paths)
	var plugins []string
	for _, rel := range paths {
		if !filepath.IsLocal(rel) || filepath.ToSlash(filepath.Clean(rel)) != rel ||
			(!strings.HasPrefix(rel, ".local/") && !strings.HasPrefix(rel, ".config/")) {
			return fileInventory{}, fmt.Errorf("invalid checkout path %q", rel)
		}
		if rest, ok := strings.CutPrefix(rel, pluginsRoot+"/"); ok {
			if name, _, nested := strings.Cut(rest, "/"); nested {
				plugins = append(plugins, pluginsRoot+"/"+name)
			}
		}
	}
	slices.Sort(plugins)
	return fileInventory{paths: paths, plugins: slices.Compact(plugins)}, nil
}

// ownsLink walks each component of the target, including missing directories
// of stale links. Cleaning the full target first would get a symlink followed
// by ".." wrong, and EvalSymlinks cannot resolve a missing target.
func ownsLink(source, path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 || !filepath.IsAbs(path) {
		return false
	}
	physical, err := resolvePath(path, false)
	return err == nil && strings.HasPrefix(physical, source+string(os.PathSeparator))
}

// resolvePath walks symlinks before interpreting later components, while
// permitting a missing suffix. For a destination home, existing components
// must be directories. Stale link ownership also needs to recognize paths
// below a former directory that has since become a regular file.
func resolvePath(path string, requireDir bool) (string, error) {
	sep := string(os.PathSeparator)
	remaining := strings.Split(path, sep)
	var resolved []string
	hops := 0
	for len(remaining) != 0 {
		component := remaining[0]
		remaining = remaining[1:]
		switch component {
		case "", ".":
			continue
		case "..":
			if len(resolved) > 0 {
				resolved = resolved[:len(resolved)-1]
			}
			continue
		}
		candidate := filepath.Join(sep+strings.Join(resolved, sep), component)
		info, err := os.Lstat(candidate)
		if err != nil {
			if !os.IsNotExist(err) && (requireDir || !missing(err)) {
				return "", err
			}
			resolved = append(resolved, component)
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if requireDir && !info.IsDir() {
				return "", fmt.Errorf("%s is not a directory", candidate)
			}
			resolved = append(resolved, component)
			continue
		}
		hops++
		if hops > 40 {
			return "", fmt.Errorf("%s: %w", path, syscall.ELOOP)
		}
		target, err := os.Readlink(candidate)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			resolved = nil
		}
		remaining = append(strings.Split(target, sep), remaining...)
	}
	return sep + strings.Join(resolved, sep), nil
}

func missing(err error) bool { return os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) }

// An unresolvable foreign link is not a directory to enumerate or prune.
// Errors reading actual directories remain failures.
func unresolvableLink(path string, err error) bool {
	if err == nil {
		return false
	}
	info, statErr := os.Lstat(path)
	return statErr == nil && info.Mode()&os.ModeSymlink != 0
}

func present(path string) (bool, error) {
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

// checkDestinationParent permits the user's usual dotfile directory links,
// but never writes through one back into this checkout. Resolve the nearest
// existing ancestor even when the destination's parent is not yet present.
func (s *session) checkDestinationParent(path string) error {
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		physical, err := filepath.EvalSymlinks(parent)
		if err == nil {
			if physical == s.Source || strings.HasPrefix(physical, s.Source+string(os.PathSeparator)) {
				return fmt.Errorf("the home destination %s points into the source checkout", path)
			}
			return nil
		}
		if !os.IsNotExist(err) || parent == filepath.Dir(parent) {
			return err
		}
	}
}

func (s *session) backup(rel string) error {
	dest := s.home(rel)
	if err := s.checkDestinationParent(dest); err != nil {
		return err
	}
	backup := dest + ".bak"
	for n := 1; ; n++ {
		exists, err := present(backup)
		if err != nil {
			return err
		}
		if !exists {
			break
		}
		backup = dest + ".bak." + strconv.Itoa(n)
	}
	if err := os.Rename(dest, backup); err != nil {
		return err
	}
	backRel, err := filepath.Rel(s.Home, backup)
	if err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "backed up %s to %s\n", rel, filepath.ToSlash(backRel))
	return nil
}

func (s *session) installLink(rel string) error {
	dest, target := s.home(rel), s.source(rel)
	if rel == rimokonRel {
		// The source installer's verified generated artifact retains its
		// internal name during the bridge. Both home commands resolve it;
		// do not install a second or independently built executable.
		target = s.source(beamRel)
	}
	if err := s.checkDestinationParent(dest); err != nil {
		return err
	}
	if s.dev {
		conflict, err := s.pluginParentConflict(rel)
		if err != nil {
			return err
		}
		if conflict != "" {
			if !s.force {
				fmt.Fprintf(s.Err, "skipped %s: its plugin folder %s isn't a directory (use --force to replace it)\n", rel, conflict)
				s.skipped = true
				return nil
			}
			if err := s.backup(conflict); err != nil {
				return err
			}
		}
	}
	exists, err := present(dest)
	if err != nil {
		return err
	}
	if exists && !ownsLink(s.Source, dest) {
		if !s.force {
			fmt.Fprintf(s.Err, "skipped %s: it exists and isn't a link into this repo (use --force to replace it)\n", rel)
			s.skipped = true
			return nil
		}
		if err := s.backup(rel); err != nil {
			return err
		}
		exists = false
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	if !exists {
		return os.Symlink(target, dest)
	}
	// Replace an owned link in one rename. If preparing the replacement fails,
	// the previous link is still there.
	stage, err := os.MkdirTemp(parent, ".beam-link-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	link := filepath.Join(stage, "link")
	if err := os.Symlink(target, link); err != nil {
		return err
	}
	if !ownsLink(s.Source, dest) {
		return fmt.Errorf("%s changed while installing it", rel)
	}
	return os.Rename(link, dest)
}

// pluginParentConflict identifies a symlink or other non-directory in the
// plugin-specific parent path. The surrounding ~/.config may legitimately be
// a user's dotfiles link, but a foreign plugin directory must not redirect
// installs or pruning into an unrelated folder.
func (s *session) pluginParentConflict(rel string) (string, error) {
	rest, ok := strings.CutPrefix(rel, pluginsRoot+"/")
	if !ok {
		return "", nil
	}
	parts := strings.Split(rest, "/")
	ancestor := pluginsRoot
	for _, part := range parts[:len(parts)-1] {
		ancestor += "/" + part
		info, err := os.Lstat(s.home(ancestor))
		if missing(err) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return ancestor, nil
		}
	}
	return "", nil
}

// pluginDirs lists visible plugin folders, including directory symlinks. The
// pruning code never descends through a directory symlink.
func (s *session) pluginDirs() ([]string, error) {
	root := s.home(pluginsRoot)
	entries, err := os.ReadDir(root)
	if missing(err) || unresolvableLink(root, err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		rel := pluginsRoot + "/" + e.Name()
		info, err := os.Stat(s.home(rel))
		// An unrelated dangling or looping plugin link is not a directory.
		// Leave it alone, just as the legacy */ directory glob did.
		if missing(err) || (err != nil && e.Type()&os.ModeSymlink != 0) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			dirs = append(dirs, rel)
		}
	}
	return dirs, nil
}

func (s *session) prune(files fileInventory, all bool) error {
	dirs := []string{".local/share/media", ".local/share/beam"}
	// On uninstall include the nested plugin directories even if the old
	// installation was --dev and today's command omitted that flag.
	for _, rel := range files.links(s.dev || all) {
		dirs = append(dirs, filepath.ToSlash(filepath.Dir(rel)))
	}
	plugins, err := s.pluginDirs()
	if err != nil {
		return err
	}
	dirs = append(dirs, plugins...)
	slices.Sort(dirs)
	dirs = slices.Compact(dirs)
	slices.Reverse(dirs)
	for _, rel := range dirs {
		if err := s.pruneDir(rel, all); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) pruneDir(rel string, all bool) error {
	if !all && rel == oldPluginRel {
		return nil
	}
	if strings.HasPrefix(rel, pluginsRoot+"/") {
		root := s.home(pluginsRoot)
		info, err := os.Stat(root)
		if missing(err) || unresolvableLink(root, err) || (err == nil && !info.IsDir()) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	// A nested folder named by the inventory may be below a user-provided
	// plugin directory symlink. Do not follow that link while pruning.
	if conflict, err := s.pluginParentConflict(rel); err != nil {
		return err
	} else if conflict != "" {
		return nil
	}
	dir := s.home(rel)
	info, err := os.Stat(dir)
	if missing(err) || unresolvableLink(dir, err) || (err == nil && !info.IsDir()) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.checkDestinationParent(dir); err != nil {
		return err
	}
	info, err = os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return s.pruneLink(dir, all)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			if err := s.pruneLink(filepath.Join(dir, entry.Name()), all); err != nil {
				return err
			}
		}
	}
	if rel == ".local/share/beam" || rel == ".local/share/media" || strings.HasPrefix(rel, pluginsRoot+"/") {
		// Like rmdir, skip nonempty directories; never recursively remove them.
		_ = syscall.Rmdir(dir)
	}
	return nil
}

func (s *session) pruneLink(path string, all bool) error {
	if !ownsLink(s.Source, path) {
		return nil
	}
	// Remove an owned retired alias even if its old source still exists.
	if !all && path != s.home(retiredCoreRel) {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !missing(err) {
			return err
		}
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	rel, err := filepath.Rel(s.Home, path)
	if err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "removed %s\n", filepath.ToSlash(rel))
	return nil
}
