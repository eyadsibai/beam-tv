package screen

import (
	"context"
	"testing"
)

func TestOffRestoresTheAppAfterMoonlightCouldNotReopen(t *testing.T) {
	w, s, out := newWorld(t)
	ctx := context.Background()
	if err := note(s.appFile(), "netflix"); err != nil {
		t.Fatal(err)
	}
	w.app, w.stopOn, w.how = "moonlight", "open moonlight", "fails"

	if code := again(s).Run(ctx, []string{"on"}); code != 0 || w.app != "home" {
		t.Fatalf("on: exit %d, TV shows %q; output %q", code, w.app, out)
	}
	if app, closed := noted(s.appFile()), noted(s.closedFile()); app != "netflix" || closed != "yes" {
		t.Errorf("after the failed reopen: tv-app = %q, tv-closed = %q; want netflix and yes", app, closed)
	}
	if code := again(s).Run(ctx, []string{"off"}); code != 0 || w.app != "netflix" {
		t.Fatalf("off: exit %d, TV shows %q; want Netflix restored; output %q", code, w.app, out)
	}
	if exists(s.appFile()) || exists(s.closedFile()) {
		t.Error("off kept the TV restore notes")
	}
}
