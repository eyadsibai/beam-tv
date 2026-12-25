package web

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// A presentation takes the cast's place on the page, and a page pinned to another TV doesn't show it.
func TestStatusShowsAPresentation(t *testing.T) {
	for _, tc := range []struct {
		pinned, says string
		shown        bool
	}{
		{"", `{"page":2,"pages":3,"tvs":["living"]}`, true},
		{"living", `{"page":2,"pages":3,"tvs":["bedroom","living"]}`, true},
		{"living", `{"page":2,"pages":3,"tvs":["bedroom"]}`, false},
		{"", `{}`, false},
	} {
		_, b := newFake(t)
		b.TV = tc.pinned
		castAsked := false
		b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
			switch {
			case args[0] == "cast":
				castAsked = true
				return true, `{"state":"playing"}`
			case slices.Contains(args, "present"):
				return true, tc.says
			}
			return true, `{"tv":{"id":"living"}}`
		}
		state := b.status()
		shown, _ := state["present"].(object)
		if (shown != nil) != tc.shown || castAsked == tc.shown {
			t.Errorf("pinned to %q, %s: shown %v, the cast asked for %v", tc.pinned, tc.says, shown, castAsked)
		}
	}
}

func TestPresentTurnsPagesOnly(t *testing.T) {
	_, b := newFake(t)
	var ran []string
	b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
		ran = append(ran, strings.Join(args, " "))
		return true, ""
	}
	for _, cmd := range []string{"next", "prev", "stop"} {
		if a, err := b.present(object{"cmd": cmd}); err != nil || !a.ok {
			t.Errorf("%s: %+v, %v", cmd, a, err)
		}
	}
	for _, cmd := range []any{"", "7", "living", nil, []any{"next"}} {
		if _, err := b.present(object{"cmd": cmd}); err == nil {
			t.Errorf("%v was taken", cmd)
		}
	}
	if want := []string{"beam present next", "beam present prev", "beam present stop"}; !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
}

func TestPage_ShowsAPresentation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node to run the page's card")
	}
	text := pageText(t)
	code := pageSection(t, text, "function el(tag", "let switching") + pageSection(t, text, "// ---- the cast", "// ---- end of the cast")
	out, err := exec.Command(node, "-e", pageCard+code+`
const say = () => [$("now").hidden, $("now-state").textContent, $("now-title").textContent, $("now-bar").style.width,
  buttons.filter((b) => !b.hidden).map((b) => b.dataset.cast + (b.disabled ? "-" : "")).join(" "),
  $("now-group").hidden ? "" : $("now-group").textContent].join("|");
showCast({ state: "error", title: "a.mp4", message: "no" });
showPages({ page: 1, pages: 4, tvs: ["living"] }); console.log(say());
showPages({ page: 4, pages: 4, tvs: ["living", "<b>"] }); console.log(say());
showCast({ state: "playing", title: "a.mp4", duration: 60, position: 30 }); console.log(say());
`).CombinedOutput()
	want := "false|Presenting|Page 1 of 4|25%|prev- next stop|\nfalse|Presenting|Page 4 of 4|100%|prev next- stop|living · <b>\n" +
		"false|Casting|a.mp4|50%|prev toggle next stop|\n"
	if err != nil || string(out) != want {
		t.Errorf("%v: the page shows\n%s, want\n%s", err, out, want)
	}
}
