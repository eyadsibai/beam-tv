//go:build linux || darwin

package rimokon

import (
	"github.com/eyadsibai/rimokon/core/internal/contract"
	"os"
	"strings"
	"testing"
)

func TestShowsTakeOnePrivatePasteWithoutATV(t *testing.T) {
	h := contract.New(t)
	const link = "https://www.netflix.com/title/81411100?profile=SECRET&sessionId=private#extra"
	h.ConfigTOML("# do not lose this\napps=['Prime Video']\n")
	h.Input(link+"\n").Run("rimokon", "shows", "add", "movie", "--kind", "movie").Want(0, "saved movie\n", "")
	file := h.Path("config", "beam", "config.toml")
	raw, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(raw), "[show.movie]") || !strings.Contains(string(raw), "movie:81411100") || !strings.Contains(string(raw), "# do not lose this") {
		t.Fatalf("the movie or existing settings are missing, err=%v", err)
	}
	for _, word := range []string{"https:", "profile", "SECRET", "sessionId", "private", "extra"} {
		if strings.Contains(string(raw), word) {
			t.Fatal("link data went to config")
		}
	}
	h.Run("rimokon", "shows").Want(0, "movie  Netflix\n", "")
	h.Run("rimokon", "shows", "remove", "movie").Want(0, "removed movie\n", "")
	h.Run("rimokon", "shows").Want(0, "", "")
}
func TestShowsNeverAcceptALinkOnTheCommandLineOrDiscloseRejectedInput(t *testing.T) {
	h := contract.New(t)
	const raw = "https://netflix.com/title/12345?key=SECRET"
	for _, attempt := range []*contract.Result{
		h.Run("rimokon", "shows", "add", "test", raw),
		h.Input("https://netflix.com.invalid/title/12345?key=SECRET\n").Run("rimokon", "shows", "add", "test"),
		h.Input(raw+"\n").Run("rimokon", "shows", "add", "test", "--kind", "SECRET"),
		h.Input("https://youtu.be/dQw4w9WgXcQ\n").Run("rimokon", "shows", "add", "test", "--kind", "movie"),
		h.Input("https://netflix.com/title/"+strings.Repeat("1", 6200)+"\n").Run("rimokon", "shows", "add", "test"),
		h.Input("https://netflix.com/title/12345?key=SECRET\n").Run("rimokon", "shows", "add", "../x"),
		h.Run("rimokon", "show", raw),
	} {
		if attempt.Code == 0 || attempt.Out != "" || strings.Contains(attempt.Err, "SECRET") || strings.Contains(attempt.Err, "https:") {
			t.Errorf("unsafe input, exit %d or private diagnostic", attempt.Code)
		}
	}
	if _, err := os.Stat(h.Path("config", "beam", "config.toml")); !os.IsNotExist(err) {
		t.Error("unsafe paste wrote settings")
	}
}
