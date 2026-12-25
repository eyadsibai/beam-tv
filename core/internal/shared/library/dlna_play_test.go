package library

import (
	"context"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/mediaserver"
)

func TestDLNAPlaybackIdentityAndFolder(t *testing.T) {
	sim := mediaserver.Start(t)
	l := Library{Name: "nas", Kind: "dlna", URL: sim.Description(), Server: mediaserver.UDN}
	encode := func(s string) string {
		t.Helper()
		v, e := dlna.EncodeID(s)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	ctx := context.Background()
	list, e := l.describeDLNA(ctx, encode("folder & <films>"), true)
	if e != nil || len(list) != 2 || list[0].Title != "Other film" || list[1].Src != l.Src(encode("nested/3")) {
		t.Fatalf("folder %v %v", list, e)
	}
	if _, e = l.describeDLNA(ctx, encode("folder & <films>"), false); e == nil {
		t.Error("queued a container")
	}
	if l.SameServer(l.URL) {
		t.Error("an unverified URL authorized playback")
	}
	moved := l
	moved.URL += "/new"
	if moved.SameServer(l.Identity()) {
		t.Error("server identity survived a change of origin")
	}
	moved = l
	moved.Server = ""
	if _, e = moved.playDLNA(ctx, encode("movie & <1>")); e == nil {
		t.Fatal("play without UDN")
	}
	sim.Set("returned_id", "different")
	if _, e = l.playDLNA(ctx, encode("movie & <1>")); e == nil || sim.Count("/media.mp4") != 0 {
		t.Fatal("metadata did not match")
	}
}
