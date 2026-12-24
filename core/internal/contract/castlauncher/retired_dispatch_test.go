//go:build linux || darwin

package castlauncher

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestBeamCastDispatch(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.30'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.40'\n[tv.kitchen]\nkind = 'chromecast'\nhost = '127.0.0.41'\n")
	h.Stub("cast", `printf 'cast [%s] %s\n' "$BEAM_TV" "$*"`)
	h.File("pause", "", 0o600)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"cast", "movie.mkv", "https://example.com/v"}, "living] play movie.mkv https://example.com/v"},
		{[]string{"cast", "--transcode", "movie.mkv"}, "living] play --transcode movie.mkv"},
		{[]string{"cast", "./pause"}, "living] play ./pause"},
		{[]string{"cast", "watch"}, "living] play watch"},
		{[]string{"-t", "box", "cast", "pause"}, "box] pause"},
		{[]string{"-t", "box", "tv", "cast", "next"}, "box] next"},
		{[]string{"-t", "box", "tv", "cast", "movie.mkv"}, "box] play movie.mkv"},
		{[]string{"-t", "box", "cast", "next"}, "box] next"},
		{[]string{"-t", "bedroom", "cast", "movie.mkv"}, "bedroom] play movie.mkv"},
		{[]string{"-t", "kitchen", "cast", "movie.mp4"}, "kitchen] play movie.mp4"},
		{[]string{"-t", "kitchen", "tv", "cast", "movie.mp4"}, "kitchen] play movie.mp4"},
		{[]string{"-t", "kitchen", "tv", "cast", "pause"}, "kitchen] pause"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			h.Beam(tc.args...).Want(0, "cast ["+tc.want+"\n", "")
		})
	}
	for _, args := range [][]string{
		{"sub-offset", "+0.5"}, {"recent", "--json"},
		{"pause"}, {"resume"}, {"toggle"}, {"next"}, {"prev"}, {"jump", "3"}, {"restart"},
		{"remove", "2"}, {"move", "2", "1"}, {"clear"}, {"stop"}, {"status", "--json"},
		{"quit"}, {"add", "b.mkv"}, {"seek", "+30"}, {"--help"},
	} {
		h.Beam(append([]string{"cast"}, args...)...).Want(0, "cast [living] "+strings.Join(args, " ")+"\n", "")
	}
	for _, args := range [][]string{{"next"}, {"prev"}, {"pause"}, {"resume"}, {"jump", "2"}, {"restart"}, {"status"}} {
		h.Beam(append([]string{"-t", "bedroom", "cast"}, args...)...).Want(0, "cast [bedroom] "+strings.Join(args, " ")+"\n", "")
	}
	h.Beam("cast").Want(1, "", "beam: usage: rimokon cast <file|dir|url>... | --library <id>...  or  rimokon cast pause|next|status|...  (rimokon cast --help)\n")
	// The old Chromecast contract selected its TV through BEAM_TV, without -t.
	h.ConfigTOML("default = 'kitchen'\n[tv.kitchen]\nkind = 'chromecast'\nhost = '127.0.0.41'\n")
	h.Beam("cast", "movie.mp4").Want(0, "cast [kitchen] play movie.mp4\n", "")
	h.Beam("tv", "cast", "movie.mp4").Want(0, "cast [kitchen] play movie.mp4\n", "")
	h.Beam("tv", "cast", "pause").Want(0, "cast [kitchen] pause\n", "")
}
