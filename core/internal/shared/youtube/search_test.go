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
	err := Search(t.Context(), "  rain   s3cret ", 15, &out)
	if err == nil || err.Error() != `ERROR: query "the search" via the link` || out.Len() != 0 {
		t.Errorf("%v %q", err, out.String())
	}
	if err := Search(t.Context(), "https://youtu.be/x?s3cret", 15, &out); err != ErrLink {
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
		{"ERROR: Unsupported URL: 'ytsearch15:cats https://example.test/?t=SeCrEt9'",
			"cats https://example.test/?t=SeCrEt9", "ERROR: Unsupported URL: 'ytsearch15:the search'"},
		{"ERROR: (cats)://x.test/?t=SeCrEt9", "(cats)", "ERROR: the link"},
		{"ERROR: (cats)+://x.test/?t=SeCrEt9", "(cats)", "ERROR: the link"},
		{"ERROR: top 10://x.test/?t=SeCrEt9", "top 10", "ERROR: the link"},
		{"ERROR: top 10-://x.test/?t=SeCrEt9", "top 10", "ERROR: the link"},
		{"ERROR: top 10.1://x.test/?t=SeCrEt9", "top 10", "ERROR: the link"},
		{"ERROR: https://x.test/?q=top 10&t=SeCrEt9", "top 10", "ERROR: the link"},
		{"ERROR: café://x.test/?t=SeCrEt9", "café", "ERROR: the link"},
		{"ERROR: café.://x.test/?t=SeCrEt9", "café", "ERROR: the link"},
		{"catséhttps://x.test/?t=SeCrEt9", "dogs", "catséthe link"},
		{"ERROR: cats https://example.test/a/SeCrEt9",
			"cats https://example.test/a", "ERROR: the link"},
		{"ERROR: no results for cats beamsearchmark0 at https://x.test/?q=cats%20dogs&k=SeCrEt9",
			"cats dogs", "ERROR: no results for cats beamsearchmark0 at the link"},
		{"ERROR: bad beamsearchmark0://x.test/?t=SeCrEt9 and BEAMSEARCHMARK0://y.test/?k=1",
			"cats", "ERROR: bad the link and the link"},
		{"ERROR: bad https://x.test/?token=SeCrEt9", "https", "ERROR: bad the link"},
		{"ERROR: bad https://x.test/?t=SeCrEt9", "https://", "ERROR: bad the link"},
		{"ERROR: bad https://x.test/?t=SeCrEt9", "://", "ERROR: bad the link"},
		{"ERROR: bad https://x.test/?t=SeCrEt9", ":", "ERRORthe search bad the link"},
		{"ERROR: bad https://x.test/?t=SeCrEt9", "//", "ERROR: bad the link"},
		{"ERROR: bad https://x.test/?t=SeCrEt9", "://x.test", "ERROR: bad the link"},
		{"ERROR: bad cats https://x.test/?t=SeCrEt9", "cats https://", "ERROR: bad the link"},
		{"ERROR: bad https://x.test/?q=cats now", "cats now", "ERROR: bad the link"},
		{"ERROR: no results for a at https://x.test/?a=1&k=SeCrEt9", "a",
			"ERROR: no results for the search at the link"},
		{"q=a%2Fb%20c a/b+c a%2fb+C a/b\u00a0c", "a/b c", "q=the search the search the search the search"},
		{"a\vb a\x1cb a\x1db a\x1eb a\x1fb", "a b", "the search the search the search the search the search"},
		{"a b", "a\x1cb", "the search"},
		{"x(cats)y and x%28cats%29y", "(cats)", "xthe searchy and xthe searchy"},
		{"x(cats) (catsy and (cats)y xcats)y", "(cats", "xthe search) (catsy and the search)y xcats)y"},
		{"(cats)y xcats)y", "cats)", "(the searchy xcats)y"},
		{"caféa", "\ufffd", "caféa"},
		{"no results for cats dogs (catsdogs)", "cats dogs", "no results for the search (catsdogs)"},
		{"ERROR: no results for ŞAHİD+cats and ŞAHİD%20cats", "ŞAHİD cats", "ERROR: no results for the search and the search"},
		{"ERROR: ŞAHİD+cats://x.test/?t=SeCrEt9", "ŞAHİD cats", "ERROR: the link"},
		{"ERROR: no results for café+bar and café%20bar", "café bar", "ERROR: no results for the search and the search"},
		{"ERROR: no results for 日本+語 and 日本%20語", "日本 語", "ERROR: no results for the search and the search"},
		{"ERROR: no results for naïve+x+y and naïve%20x%20y", "naïve x y", "ERROR: no results for the search and the search"},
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
		// Whether an edge is checked at all goes by the search's own letter there, an ASCII
		// letter or digit only, as tvcommon's _search_pattern has it
		{"éi- İi i", "ı", "éthe search- the searchthe search the search"},
		{"1ı.y/z", "İ", "1the search.y/z"},
		{" İI+ı%20SİGMa%20iI+I SıGMA", "ıI+I SIGMa", " the search%20the search"},
	} {
		if got := nameNoSearch(c.text, c.query); got != c.want {
			t.Errorf("nameNoSearch(%q, %q) = %q, want %q", c.text, c.query, got, c.want)
		}
	}
}

func TestHideSearch(t *testing.T) {
	for _, c := range []struct{ text, query string }{
		{"ERROR: no results for ŞAHİD+cats\nERROR: done", "ŞAHİD cats"},
		{"ERROR: no results for ŞAHİD%20cats\nERROR: done", "ŞAHİD cats"},
		{"ERROR: no results for café+bar\nERROR: done", "café bar"},
		{"ERROR: no results for 日本+語\nERROR: done", "日本 語"},
		{"ERROR: no results for naïve+x+y\nERROR: done", "naïve x y"},
	} {
		got := hideSearch(c.text, c.query)
		if want := "(a line about the search, left out)\nERROR: done"; got != want {
			t.Errorf("hideSearch(%q, %q) = %q, want %q", c.text, c.query, got, want)
		}
	}
}

// These original log cases combine the search, encoded queries, and a different
// private link in one multiline tool failure.
func TestRetiredLogSearchFixtures(t *testing.T) {
	const link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ&token=s3cretT0ken"
	text := "[youtube:search] Downloading page 1\n" +
		"ERROR: [youtube] 'Cats  And Dogs' query failed\n" +
		"ERROR: no results for cats%20and%20dogs\n" +
		"WARNING: ytsearch15 took long\n" +
		"ERROR: Unsupported URL: " + link + "\nERROR: unable to download"
	const hidden = "(a line about the search, left out)"
	want := strings.Repeat(hidden+"\n", 4) + "ERROR: Unsupported URL: the link\nERROR: unable to download"
	if got := hideSearch(text, " cats and   dogs "); got != want {
		t.Errorf("hideSearch returned %q, want %q", got, want)
	}
	text = "ERROR: no results for cats https://example.test/x\nERROR: done"
	if got := hideSearch(text, "cats https://example.test/x"); got != hidden+"\nERROR: done" {
		t.Errorf("hideSearch with link in query = %q", got)
	}
	const original = "no results for CATS  and Dogs at cats%20and%20dogs, cats+and+dogs"
	const redacted = "no results for the search at the search, the search"
	if got := nameNoSearch(original, " cats and dogs "); got != redacted {
		t.Errorf("nameNoSearch = %q, want %q", got, redacted)
	}
}
