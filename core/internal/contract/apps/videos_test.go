//go:build linux || darwin

package apps

// beam videos: the videos in BEAM_VIDEO_DIRS (~/Videos, ~/Downloads and ~/Movies by default),
// newest first, as JSON, for the caster's list. test_beam_status.py has what it lists and in
// what order; here is what's around that: links, folders it can't read, names that need
// escaping, how a folder is written.

import (
	"os"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// video makes a file in the home, changed at mtime (seconds), size bytes long.
func video(t *testing.T, h *contract.Home, path string, mtime int64, size int) {
	t.Helper()
	if err := os.MkdirAll(h.Path(path, ".."), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.Path(path), make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Unix(mtime, 0)
	if err := os.Chtimes(h.Path(path), when, when); err != nil {
		t.Fatal(err)
	}
}

func TestVideos_LinksAndFolders(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	video(t, h, "Videos/in.mkv", 5000, 1)
	video(t, h, "Elsewhere/out.mkv", 4000, 2)
	video(t, h, "Elsewhere/deep/a/b/c.mkv", 3000, 3)
	video(t, h, "Videos/sub.mkv", 2000, 4)
	video(t, h, "Videos/linked.mkv", 1000, 5)
	must(t, os.Symlink(h.Path("Elsewhere"), h.Path("Movies")))           // a folder it's given is followed
	must(t, os.Symlink(h.Path("Elsewhere"), h.Path("Videos", "inside"))) // one in it isn't
	must(t, os.Mkdir(h.Path("Videos", "sub.srt"), 0o700))                // a folder isn't subtitles
	must(t, os.WriteFile(h.Path("Elsewhere", "subs"), nil, 0o600))
	must(t, os.Symlink(h.Path("Elsewhere", "subs"), h.Path("Videos", "linked.en.srt"))) // a link to a file is
	video(t, h, "Videos/in..srt", 1, 0)                                                 // in.<anything>.srt, nothing between the dots too
	home := h.Dir
	h.Beam("videos").Want(0, `[
  {
    "mtime": 5000,
    "size": 1,
    "subtitles": true,
    "path": "`+home+`/Videos/in.mkv",
    "name": "in.mkv",
    "folder": "~/Videos"
  },
  {
    "mtime": 4000,
    "size": 2,
    "subtitles": false,
    "path": "`+home+`/Movies/out.mkv",
    "name": "out.mkv",
    "folder": "~/Movies"
  },
  {
    "mtime": 3000,
    "size": 3,
    "subtitles": false,
    "path": "`+home+`/Movies/deep/a/b/c.mkv",
    "name": "c.mkv",
    "folder": "~/Movies/deep/a/b"
  },
  {
    "mtime": 2000,
    "size": 4,
    "subtitles": false,
    "path": "`+home+`/Videos/sub.mkv",
    "name": "sub.mkv",
    "folder": "~/Videos"
  },
  {
    "mtime": 1000,
    "size": 5,
    "subtitles": true,
    "path": "`+home+`/Videos/linked.mkv",
    "name": "linked.mkv",
    "folder": "~/Videos"
  }
]
`, "")
	// A folder given with a slash at its end, or two, is written without
	h.With("BEAM_VIDEO_DIRS="+home+"/Videos//").Beam("videos").WantMatch(0,
		`\[\n  \{\n    "mtime": 5000,\n    "size": 1,\n    "subtitles": true,\n    "path": "`+home+`/Videos//in.mkv",\n`+
			`    "name": "in.mkv",\n    "folder": "~/Videos"\n  \},\n(?s:.*)`, "")
}

// Three folders down at most, in a folder it's given: a video deeper isn't listed.
func TestVideos_ThreeFoldersDownAtMost(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	video(t, h, "Downloads/a/b/c/in.mkv", 2000, 1)
	video(t, h, "Downloads/a/b/c/d/deep.mkv", 3000, 1)
	h.Beam("videos").Want(0, `[
  {
    "mtime": 2000,
    "size": 1,
    "subtitles": false,
    "path": "`+h.Dir+`/Downloads/a/b/c/in.mkv",
    "name": "in.mkv",
    "folder": "~/Downloads/a/b/c"
  }
]
`, "")
}

// A folder it can't read is passed over; the rest are listed.
func TestVideos_AFolderItCantRead(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads any folder")
	}
	h := contract.New(t)
	video(t, h, "Videos/shut/x.mkv", 2000, 1)
	video(t, h, "Videos/y.mkv", 1000, 1)
	must(t, os.Chmod(h.Path("Videos", "shut"), 0))
	t.Cleanup(func() { os.Chmod(h.Path("Videos", "shut"), 0o700) })
	h.Beam("videos").Want(0, `[
  {
    "mtime": 1000,
    "size": 1,
    "subtitles": false,
    "path": "`+h.Dir+`/Videos/y.mkv",
    "name": "y.mkv",
    "folder": "~/Videos"
  }
]
`, "")
}

// JSON as Python's json.dumps wrote it: only quotes, backslashes and control characters
// escaped, the rest as it is.
func TestVideos_NamesThatNeedEscaping(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	name := "a \"b\" \\ c\td\x7fé ☔.mkv"
	video(t, h, "Videos/"+name, 1000, 1)
	h.Beam("videos").Want(0, `[
  {
    "mtime": 1000,
    "size": 1,
    "subtitles": false,
    "path": "`+h.Dir+`/Videos/a \"b\" \\ c\td`+"\x7f"+`é ☔.mkv",
    "name": "a \"b\" \\ c\td`+"\x7f"+`é ☔.mkv",
    "folder": "~/Videos"
  }
]
`, "")
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
