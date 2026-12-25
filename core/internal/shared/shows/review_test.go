package shows

import "testing"

// What the browser's address bar holds in the countries this is for, and what a paste brings along.
func TestShowLinksAsPeopleCopyThem(t *testing.T) {
	for link, want := range map[string]Title{
		"https://www.netflix.com/sa-en/title/81411100":                                              {"Netflix", "81411100"},
		"https://www.netflix.com/sa/title/81411100":                                                 {"Netflix", "81411100"},
		"https://www.netflix.com/eg-ar/title/81411100?s=a":                                          {"Netflix", "81411100"},
		"https://WWW.Netflix.com/title/81411100/":                                                   {"Netflix", "81411100"},
		" https://www.netflix.com/title/81411100 \r":                                                {"Netflix", "81411100"},
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&pp=ygU%3D":                                     {"YouTube", "dQw4w9WgXcQ"},
		"https://www.primevideo.com/-/ar/detail/0ABCDEFGHIJKLMNOPQRSTUVWXY/ref=atv_hm":              {"Prime Video", "0ABCDEFGHIJKLMNOPQRSTUVWXY"},
		"https://www.primevideo.com/detail/0ABCDEFGHIJKLMNOPQRSTUVWXY/ref=atv_hm_hom_c_1":           {"Prime Video", "0ABCDEFGHIJKLMNOPQRSTUVWXY"},
		"https://www.primevideo.com/region/eu/detail/0ABCDEFGHIJKLMNOPQRSTUVWXY/ref=atv_hm_hom_c_1": {"Prime Video", "0ABCDEFGHIJKLMNOPQRSTUVWXY"},
	} {
		if got, err := Parse(link, ""); err != nil || got != want {
			t.Errorf("%q: %+v, %v", link, got, err)
		}
	}
}

// Nothing but the ID goes on, whatever the link has around it.
func TestShowLinksThatPretend(t *testing.T) {
	for _, link := range []string{
		"https://www.netflix.com/xx-yy/zz/title/81411100", "https://www.netflix.com/browse/title/81411100", "https://www.netflix.com/../title/81411100",
		"https://www.netflix.com/title/%38%2e%2e", "https://www.netflix.com/title/٨١٤١١١٠٠", "https://www.netflix.com/title/81411100%0a", "https://www.netflix.com/title/81411100%00",
		"https://www.netflix.com%2f@evil.example/title/1", "https://www.netflix.com\\@evil.example/title/1", "https://nеtflix.com/title/1", "https://evil.example#https://www.netflix.com/title/1",
		"javascript:https://www.netflix.com/title/1", "//www.netflix.com/title/1", "market://launch?id=com.netflix.ninja", "https://youtu.be/dQw4w9WgXc'", "https://youtu.be/dQw4w9WgXc$",
		"https://youtu.be/-Qw4w9WgXcQ%20-n", "https://www.primevideo.com/region/eu/x/detail/0ABCDEFGHIJKLMNOPQRSTUVWXY", "https://watch.plex.tv/movie/a%5Cb",
	} {
		if got, err := Parse(link, ""); err == nil {
			t.Errorf("%q became %+v", link, got)
		}
	}
	for _, kind := range []string{"movie:movie", "movie&x=1", ":", "Movie", " movie"} {
		if got, err := Parse("https://www.netflix.com/title/81411100", kind); err == nil {
			t.Errorf("kind %q became %+v", kind, got)
		}
	}
}
