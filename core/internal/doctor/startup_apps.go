package doctor

import (
	"fmt"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// checkStartupApps names the startup volumes that never count, as they go by the app's ID on the
// TV: an app Rimokon knows that has another one there, and what looks like a misspelt app. About
// others it says nothing: Rimokon doesn't know every app.
func checkStartupApps(r *Report, tv *config.Dict, limits *config.VolumeLimits) {
	kind := tv.Value("kind")
	if !device.About(kind).OpensApps {
		return // it opens no apps
	}
	name := tv.Value("name")
	for _, app := range limits.StartupApps(name) {
		names := fmt.Sprintf("app_startup in [volume_limits.tv.%s] names %s, ", name, py.Repr(app))
		known := apps.Find(app)
		if known == nil {
			if like := similarApp(kind, app); like != "" {
				r.add("config", Warn, "volume limits", names+"an app Rimokon doesn't know",
					fmt.Sprintf("did you mean %s? rimokon -t %s apps --all lists the IDs", like, name))
			}
			continue
		}
		ids := known.IDs(kind)
		if len(ids) == 0 || slices.Contains(ids, app) {
			continue
		}
		here := strings.Join(ids, " or ")
		r.add("config", Warn, "volume limits", fmt.Sprintf("%sbut %s is %s on this TV; this volume is not applied", names, known.Label, here), "use "+here+" there")
	}
}

// similarApp is the ID on a kind of TV of the app whose name or ID there is nearly name, "" for
// none. IDs in digits are left out: other apps' may be as near.
func similarApp(kind, name string) string {
	typed := []rune(apps.Norm(name))
	if strings.Trim(name, "0123456789") == "" {
		return ""
	}
	for _, app := range apps.Known(kind) {
		ids := app.IDs(kind)
		for _, known := range append(app.Names(), ids...) {
			if nearly(typed, []rune(apps.Norm(known))) {
				return ids[0]
			}
		}
	}
	return ""
}

// nearly says whether one letter was added, left out, mistaken or swapped with the next; in a
// word of eight letters or more, two. Words of four or fewer are too short to tell.
func nearly(a, b []rune) bool {
	short, most := min(len(a), len(b)), 1
	if short <= 4 {
		return false
	}
	if short >= 8 {
		most = 2
	}
	// The distance between the beginnings of a and b, a row for each letter of a
	before, last := []int(nil), make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := range a {
		row := make([]int, len(b)+1)
		row[0] = i + 1
		for j := range b {
			change := 1
			if a[i] == b[j] {
				change = 0
			}
			row[j+1] = min(last[j]+change, last[j+1]+1, row[j]+1)
			if i > 0 && j > 0 && a[i] == b[j-1] && a[i-1] == b[j] {
				row[j+1] = min(row[j+1], before[j-1]+1)
			}
		}
		before, last = last, row
	}
	return last[len(b)] <= most
}
