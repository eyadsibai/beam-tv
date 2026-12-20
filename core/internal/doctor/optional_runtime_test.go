package doctor

import (
	"context"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

func TestDoctorWithoutExtractorOrJQ(t *testing.T) {
	l := newLab(t, "BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\n")
	delete(l.tools, "jq")
	delete(l.tools, "yt-dlp")
	r := l.Run(context.Background())
	if !r.OK() {
		t.Errorf("optional runtime tools made the doctor fail: %s", r.Text())
	}
	seen := false
	for _, c := range r.Checks {
		if c.Group != "tools" {
			continue
		}
		if c.Title == "jq" {
			t.Errorf("obsolete jq check: %+v", c)
		}
		if c.Title == "yt-dlp" {
			seen = true
			want := Check{Group: "tools", Status: Warn, Title: "yt-dlp", Detail: "not installed; optional for casting web links and listing YouTube search results", Fix: installhint.YTDLP.Hint()}
			if c != want {
				t.Errorf("downloader check: got %+v, want %+v", c, want)
			}
		}
	}
	if !seen {
		t.Error("doctor did not mention the optional downloader")
	}
}
