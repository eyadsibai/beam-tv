//go:build linux || darwin

package library

import (
	"strings"
	"testing"
)

func TestDocumentedLibrarySearchCommands(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")

	// A query is required. The guide supplies a concrete search term.
	l.beam(l.h, "search").Want(1, "", searchUsage)
	result := l.beam(l.h, "search", "arrival")
	if result.Code != 0 || !strings.Contains(result.Out, "jf:m1") || result.Err != "" {
		t.Fatal("the documented movie search did not return its library ID")
	}
	found := false
	for _, request := range l.jf.requests() {
		if request.Path == "/Items" && request.Query.Get("searchTerm") == "arrival" {
			found = true
		}
	}
	if !found {
		t.Fatal("the documented search did not reach the library as written")
	}

	l.jf.items()
	l.beam(l.h, "search", "--", "-30-").Want(0, "nothing found\n", "")
	wantEqual(t, "dash-prefixed search term", l.jf.last(t, "/Items").Query.Get("searchTerm"), "-30-")
}
