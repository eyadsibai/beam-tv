package youtube

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsLink(t *testing.T) {
	for s, want := range map[string]bool{
		"https://youtu.be/x": true, "  HTTP://example.com/a?b=c \n": true, "http://x": true,
		"https://": false, "cats https://youtu.be/x": false, "https://a b": false, "ftp://x": false, "rain": false,
	} {
		if IsLink(s) != want {
			t.Errorf("IsLink(%q) = %v", s, !want)
		}
	}
}

// TestSearchErrorsKeepTheSearchOut: yt-dlp's last line, without the search or any link.
func TestSearchErrorsKeepTheSearchOut(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf 'ERROR: query \"rain s3cret\" via https://www.youtube.com/r?q=s3cret\\n' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var out strings.Builder
	err := Search("  rain   s3cret ", 15, &out)
	if err == nil || err.Error() != `ERROR: query "the search" via the link` || out.Len() != 0 {
		t.Errorf("%v %q", err, out.String())
	}
	if err := Search("https://youtu.be/x?s3cret", 15, &out); err != ErrLink {
		t.Errorf("a link: %v", err)
	}
}

func TestAFailedSearchNeverNamesTheSearch(t *testing.T) {
	got := nameNoSearch("ERROR: no results for CATS  and Dogs at cats%20and%20dogs or cats+and+dogs $1", "cats and dogs")
	if got != "ERROR: no results for the search at the search or the search $1" {
		t.Fatal(got)
	}
	if got := nameNoSearch("yt-dlp failed", " "); got != "yt-dlp failed" {
		t.Fatal(got)
	}
}

// The search goes first, as a mark with no space: a search with a link in it leaves none of
// its words, and a link with the search in it leaves none of the link (tvcommon.search_error).
func TestSearchError(t *testing.T) {
	for _, c := range []struct{ err, query, want string }{
		{"ERROR: no results at https://www.youtube.com/results?search_query=cats&sp=SeCrEt9 now",
			"cats", "ERROR: no results at the link now"},
		{"ERROR: no results for cats at https://www.youtube.com/results?q=cats",
			"cats", "ERROR: no results for the search at the link"},
		{"ERROR: no results for Cats https://example.test/?t=SeCrEt9",
			"cats  https://example.test/?t=SeCrEt9", "ERROR: no results for the search"},
		{"ERROR: no results for cats beamsearchmark0 at https://x.test/?q=cats%20dogs&k=SeCrEt9",
			"cats dogs", "ERROR: no results for cats  at the link"},
		{"ERROR: bad https://x.test/?token=SeCrEt9", "https", "ERROR: bad the link"},
		{"ERROR: no results for a at https://x.test/?a=1&k=SeCrEt9", "a",
			"ERROR: no results for the search at the link"},
		{"q=a%2Fb%20c a/b+c a%2fb+C a/b\u00a0c", "a/b c", "q=the search the search the search the search"},
		{"no results for cats dogs (catsdogs)", "cats dogs", "no results for the search (catsdogs)"},
	} {
		if got := searchError(c.err, c.query); got != c.want {
			t.Errorf("searchError(%q, %q) = %q, want %q", c.err, c.query, got, c.want)
		}
	}
}

// İ (U+0130) and ı (U+0131) are cases of i, as Python's re.IGNORECASE has them: in the
// search, in the text, in its URL-encoded forms, and in a link's scheme (#345's review).
func TestSearchErrorDottedAndDotlessI(t *testing.T) {
	for _, c := range []struct{ err, query, want string }{
		{"ERROR: İSTANBUL failed", "istanbul", "ERROR: the search failed"},
		{"ERROR: ıstanbul failed", "ISTANBUL", "ERROR: the search failed"},
		{"ERROR: x İSTANBUL://y", "istanbul", "ERROR: x the link"},
		{"ERROR: istanbul and ISTANBUL", "İstanbul", "ERROR: the search and the search"},
		{"a+İ a%20ı", "a i", "the search the search"},
		{"ERROR: x İSTANBUL://y", "cats", "ERROR: x the link"},
		{"ERROR: aİb://y", "cats", "ERROR: the link"},
	} {
		if got := searchError(c.err, c.query); got != c.want {
			t.Errorf("searchError(%q, %q) = %q, want %q", c.err, c.query, got, c.want)
		}
	}
}

// A line about the search is left out whatever case its i's are in. Python's str.lower made
// İ two letters (i and a dot), so it kept such lines; Go leaves them out.
func TestHideSearchDottedAndDotlessI(t *testing.T) {
	for _, c := range []struct{ text, query, want string }{
		{"ERROR: İSTANBUL failed\nok", "istanbul", "(a line about the search, left out)\nok"},
		{"ERROR: ıstanbul failed", "ISTANBUL", "(a line about the search, left out)"},
		{"ERROR: istanbul failed", "İstanbul", "(a line about the search, left out)"},
		{"ERROR: x İSTANBUL://y", "cats", "ERROR: x the link"},
		{"ERROR: kept", "istanbul", "ERROR: kept"},
	} {
		if got := hideSearch(c.text, c.query); got != c.want {
			t.Errorf("hideSearch(%q, %q) = %q, want %q", c.text, c.query, got, c.want)
		}
	}
}

// The search is written out only as a whole word, and for that İ, ı, ſ and K (the Kelvin
// sign) are letters, as Python's [A-Za-z0-9] has them under re.IGNORECASE: otherwise a match
// that starts after one takes the place of the one Python makes, and leaves another form of
// the search in the text (#345's review fuzz).
func TestNameNoSearchWordEdges(t *testing.T) {
	for _, c := range []struct{ text, query, want string }{
		{"İkILO+kilo%20KİLO kılo", "kILO kilo", "İkILO+the search kılo"},
		{"İstanbul", "stanbul", "İstanbul"},
		{"ſcats ıcats catsK catsİ écats", "cats", "ſcats ıcats catsK catsİ éthe search"},
	} {
		if got := nameNoSearch(c.text, c.query); got != c.want {
			t.Errorf("nameNoSearch(%q, %q) = %q, want %q", c.text, c.query, got, c.want)
		}
	}
}
