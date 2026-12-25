package apps

import (
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/kindtable"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

// What each kind of TV can open of your favourites, when it hasn't listed its apps and when it has:
// recorded in testdata/kinds.txt (RIMOKON_GOLDEN=write records it again).
func TestCheckOfEachKind(t *testing.T) {
	kinds := []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec", "toaster"}
	table := kindtable.New(kinds...)
	favourites := []string{"Netflix", "YouTube", "com.example.app", "nosuchapp"}
	for _, kind := range kinds {
		tv := &TV{Name: "box", Kind: kind}
		if kind == "roku" {
			tv.MissingList = "the Roku didn't list its installed channels"
		}
		table.Add(kind, kind, "no list", py.Dumps(Check(favourites, tv, nil, false), false))
		table.Add(kind, kind, "a list", py.Dumps(Check(favourites, tv, []Listed{{ID: "org.example.netflix", Name: "Netflix"}}, true), false))
	}
	table.Hold(t, filepath.Join("testdata", "kinds.txt"))
}
