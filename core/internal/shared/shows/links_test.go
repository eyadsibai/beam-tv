package shows

import (
	"strings"
	"testing"
)

func TestShowLinksOnlyKeepPublicIdentifiers(t *testing.T) {
	for _, v := range []struct{ link, kind, service, id string }{
		{"www.netflix.com/title/81411100?trackId=SECRET&source=whatever#comment", "movie", "Netflix", "movie:81411100"},
		{"netflix.com/watch/80017467?session=SECRET", "episode", "Netflix", "episode:80017467"},
		{"www.netflix.com/title/81411100", "", "Netflix", "81411100"},
		{"youtu.be/dQw4w9WgXcQ?si=SECRET", "", "YouTube", "dQw4w9WgXcQ"},
		{"www.youtube.com/watch?list=SECRET&v=dQw4w9WgXcQ&t=16s", "", "YouTube", "dQw4w9WgXcQ"},
		{"youtube.com/shorts/dQw4w9WgXcQ#SECRET", "", "YouTube", "dQw4w9WgXcQ"},
		{"www.disneyplus.com/video/8e06a8b7-d667-4e31-939d-f40a6dd78a88", "movie", "Disney+", "movie:8e06a8b7-d667-4e31-939d-f40a6dd78a88"},
		{"shahid.mbc.net/ar/series/%D9%82%D9%84%D8%A8/series-98765?session=SECRET", "", "Shahid", "series-98765"},
		{"shahid.mbc.net/en/movies/name/movie-122", "", "Shahid", "movie-122"},
		{"www.primevideo.com/detail/A-Title/B00123456X?tag=SECRET", "", "Prime Video", "B00123456X"},
		{"watch.plex.tv/show/red-panda?target=SECRET", "", "Plex", "red-panda"},
	} {
		got, err := Parse("https://"+v.link, v.kind)
		if err != nil || got != (Title{Service: v.service, ID: v.id}) || !got.Valid() {
			t.Errorf("expected %s %s, got %+v, %v", v.service, v.id, got, err)
		}
	}
}
func TestShowRejectsArbitraryTargetsAndNeverRepeatsThePaste(t *testing.T) {
	for _, bad := range []string{"http://netflix.com/title/1", "https://netflix.com.evil.example/title/1", "https://bad@netflix.com/title/5", "https://netflix.com:443/title/1", "https://www.youtube.com:444/watch?v=dQw4w9WgXcQ", "https://example.test/?v=dQw4w9WgXcQ", "https://youtu.be/dQw4w9WgXcQ/extras", "https://youtube.com/watch?v=dQw4w9WgXcQ&v=01234567890", "https://www.netflix.com/title/2%2F3", "https://www.netflix.com/title/2%0a", "https://netflix.com/title/2;exit", "https://netflix.com/title/../4", "https://youtu.be/short", "https://www.youtube.com/redirect?q=one", "https://youtube.com/@channel", "https://youtu.be/dQw4w9WgXcQ\nerr", "https://app.plex.tv/desktop/#!/server/a/details?key=1", "https://watch.plex.tv/movie/foo%2Fbar", "https://netflix.com./title/45", "https://shahid.mbc.net/en/series/x/episode-text", "https://www.primevideo.com/detail/short", "https://www.disneyplus.com/browse/entity-1234", "https://www.disneyplus.com/video/broken"} {
		if got, err := Parse(bad+"?token=SECRET", ""); err == nil || got != (Title{}) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("unsafe link #%d yielded %v,%v", len(bad), got, err)
		}
	}
	for _, bad := range []Title{{"Netflix", "episode:1&next=evil"}, {"Shahid", "https://shahid.mbc.net/"}, {"Netflix", "1;id"}, {"Plex", "../movie"}, {"Plex", "invite:"}, {"YouTube", "anything@tv"}, {"Prime Video", "url --bad"}, {"Disney+", "movie:123"}, {"Rimokon", "123"}, {"Netflix", "http:foo"}, {"netflix", "series:1"}, {"Disney+", "episode:8e06a8b7-d667-4e31-939d-f40a6dd78a88"}} {
		if bad.Valid() {
			t.Errorf("accepted edited record %v", bad)
		}
	}
	if _, err := Parse("https://youtu.be/dQw4w9WgXcQ", "series"); err == nil {
		t.Error("YouTube took a kind")
	}
}
