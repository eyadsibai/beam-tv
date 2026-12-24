package caster

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// Synthetic credential values are compared without ever printing the header.
const linkCookieValue = "test-only-link-cookie"

func cookieMedia(t *testing.T, address, cookies string) Media {
	t.Helper()
	o := py.NewObject().Set("url", address).Set("cookies", cookies).
		Set("http_headers", headers("Cookie", "unscoped-test-value", "X-Test", "preserved"))
	l := linkOf(o, "")
	if l == nil || len(l.Media) != 1 {
		t.Fatal("no selected media")
	}
	return l.Media[0]
}

func expectLinkCookies(t *testing.T, req *http.Request, names ...string) {
	t.Helper()
	got := req.Cookies()
	if len(got) != len(names) {
		t.Fatalf("cookie count at %s%s: got %d, want %d", req.URL.Host, req.URL.EscapedPath(), len(got), len(names))
	}
	for i, cookie := range got {
		if cookie.Name != names[i] || cookie.Value != linkCookieValue {
			t.Fatalf("cookie scope or value differs at %s%s (position %d)", req.URL.Host, req.URL.EscapedPath(), i)
		}
	}
}

func TestLinkCookiesAreScopedForEveryMediaRequest(t *testing.T) {
	const media = "https://media.example.test"
	const page = "https://page.example.test"
	const cdn = "https://cdn.example.test"
	cookies := strings.Join([]string{
		"sid=" + linkCookieValue + "; Domain=.example.test; Path=/stream; Secure; Expires=4102444800",
		"root=" + linkCookieValue + "; Domain=media.example.test; Path=/",
		"defaultpath=" + linkCookieValue + "; Domain=media.example.test",
		"expired=" + linkCookieValue + "; Domain=media.example.test; Path=/; Expires=1",
		"badexpiry=" + linkCookieValue + "; Domain=media.example.test; Path=/; Expires=invalid",
		"foreign=" + linkCookieValue + "; Domain=unrelated.test; Path=/",
		"lookalike=" + linkCookieValue + "; Domain=dia.example.test; Path=/",
		"badpath=" + linkCookieValue + "; Domain=media.example.test; Path=stream",
		"unscoped=" + linkCookieValue,
	}, "; ")
	w := onWeb(t, map[string]func(*http.Request) *http.Response{
		media + "/stream/index.m3u8":   answer(200, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\nseg.ts\n/streaming/other.ts\n/stream%2Fescaped.ts\n"+page+"/stream/page.ts\n"+cdn+"/stream/cdn.ts\n/stream/away.ts\n"),
		media + "/stream/key.bin":      answer(200, "key"),
		media + "/stream/seg.ts":       answer(200, "one"),
		media + "/streaming/other.ts":  answer(200, "two"),
		media + "/stream%2Fescaped.ts": answer(200, "three"),
		page + "/stream/page.ts":       answer(200, "four"),
		cdn + "/stream/cdn.ts":         answer(200, "five"),
		media + "/stream/away.ts":      answer(302, "", "Location", page+"/stream/jump.ts"),
		page + "/stream/jump.ts":       answer(302, "", "Location", media+"/stream/return.ts"),
		media + "/stream/return.ts":    answer(200, "six"),
	})
	path, get, logs := relaying(t, cookieMedia(t, media+"/stream/index.m3u8", cookies), page+"/watch")
	playlist := get("GET", path)
	if playlist.Code != 200 {
		t.Fatalf("playlist failed: %d", playlist.Code)
	}
	lines := strings.Split(strings.TrimSpace(playlist.Body.String()), "\n")
	if len(lines) != 8 {
		t.Fatal("playlist did not retain its key and six segments")
	}
	_, key, _ := strings.Cut(strings.TrimSuffix(lines[1], `"`), `URI="`)
	if got := get("GET", key); got.Code != 200 {
		t.Fatalf("playlist key failed: %d", got.Code)
	}
	for _, entry := range lines[2:] {
		if got := get("GET", entry); got.Code != 200 {
			t.Fatalf("segment failed: %d", got.Code)
		}
	}
	wants := [][]string{{"sid", "root", "defaultpath"}, {"sid", "root", "defaultpath"}, {"sid", "root", "defaultpath"}, {"root"}, {"root"}, {}, {}, {"sid", "root", "defaultpath"}, {}, {}}
	if len(w.asked) != len(wants) {
		t.Fatalf("got %d media requests; want %d", len(w.asked), len(wants))
	}
	for i, r := range w.asked {
		expectLinkCookies(t, r, wants[i]...)
	}
	if strings.Contains(logs(), linkCookieValue) || strings.Contains(playlist.Body.String(), linkCookieValue) {
		t.Fatal("cookie left the private relay")
	}
	if w.asked[0].Header.Get("X-Test") != "preserved" {
		t.Fatal("ordinary headers no longer pass through")
	}
}

func TestLinkCookieSecurePortAndExpiry(t *testing.T) {
	for _, row := range []struct {
		name, source, target string
		original, redirected []string
	}{
		{"upgrade", "http://media.example.test/v", "https://media.example.test/v", []string{"plain"}, []string{"tls", "plain"}},
		{"downgrade", "https://media.example.test/v", "http://media.example.test/v", []string{"tls", "plain"}, nil},
		{"port", "https://media.example.test/v", "https://media.example.test:8443/v", []string{"tls", "plain"}, nil},
		{"host", "https://media.example.test/v", "https://other.example.test/v", []string{"tls", "plain"}, nil},
		{"case and port", "https://MEDIA.example.test/v", "https://media.example.test:443/v", []string{"tls", "plain"}, []string{"tls", "plain"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			w := onWeb(t, map[string]func(*http.Request) *http.Response{
				row.source: answer(302, "", "Location", row.target),
				row.target: answer(200, "video"),
			})
			raw := "tls=" + linkCookieValue + "; Domain=.example.test; Path=/; Secure; plain=" + linkCookieValue + "; Domain=.example.test; Path=/; expired=" + linkCookieValue + "; Domain=.example.test; Path=/; Expires=0"
			path, get, _ := relaying(t, cookieMedia(t, row.source, raw), "")
			if got := get("GET", path); got.Code != 200 || len(w.asked) != 2 {
				t.Fatalf("redirect failed: status %d, requests %d", got.Code, len(w.asked))
			}
			expectLinkCookies(t, w.asked[0], row.original...)
			expectLinkCookies(t, w.asked[1], row.redirected...)
		})
	}
}

func TestLinkCookiesStayWithTheirSelectedFormat(t *testing.T) {
	const picture = "https://pic.example.test/picture"
	const sound = "https://snd.example.test/sound"
	const page = "https://page.example.test/watch"
	o := py.NewObject().Set("cookies", "top="+linkCookieValue+"; Domain=.example.test; Path=/").
		Set("requested_formats", []any{
			py.NewObject().Set("url", picture).Set("cookies", "pic="+linkCookieValue+"; Domain=.example.test; Path=/; Secure"),
			py.NewObject().Set("url", sound),
		})
	l := linkOf(o, "")
	w := onWeb(t, map[string]func(*http.Request) *http.Response{picture: answer(200, "v"), sound: answer(200, "a")})
	s, get, _ := relayServer(t, &Page{URL: page}, l.Media...)
	for _, r := range s.relays {
		if result := get("GET", r.address("v", r.url)); result.Code != 200 {
			t.Fatalf("stream failed: %d", result.Code)
		}
	}
	if len(w.asked) != 2 {
		t.Fatalf("got %d requests; want 2", len(w.asked))
	}
	expectLinkCookies(t, w.asked[0], "pic")
	expectLinkCookies(t, w.asked[1])
}

func TestLinkRetryOnlyForSelectedDASH(t *testing.T) {
	const direct = `{"url":"https://media.example.test/v.mp4","protocol":"https","height":1080,"vcodec":"avc1","acodec":"mp4a"}`
	const dash = `{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mpd","protocol":"http_dash_segments","height":2160,"vcodec":"vp9","acodec":"mp4a"}`
	const split = `{"id":"fixture","extractor_key":"Generic","requested_formats":[{"url":"https://media.example.test/v.mp4","protocol":"https","height":2160,"vcodec":"vp9","acodec":"none"},{"url":"https://media.example.test/a.mpd","protocol":"http_dash_segments_generator","vcodec":"none","acodec":"opus"}]}`
	const alternative = `{"id":"fixture","extractor_key":"Generic","requested_formats":[{"url":"https://media.example.test/v.m3u8","protocol":"m3u8_native","height":720,"vcodec":"avc1","acodec":"none"},{"url":"https://media.example.test/a.m4a","protocol":"https","vcodec":"none","acodec":"mp4a"}]}`
	for _, row := range []struct {
		name, first, second string
		retry, fail         bool
		height              int
	}{
		{"successful choice", direct, alternative, false, false, 1080},
		{"DASH video", dash, alternative, true, false, 720},
		{"DASH audio", split, alternative, true, false, 720},
		{"DASH with nonweb URL", `{"id":"fixture","extractor_key":"Generic","url":"file:///local","protocol":"http_dash_segments","vcodec":"avc1","acodec":"mp4a"}`, alternative, true, false, 720},
		{"no alternative", dash, "", true, true, 0},
		{"still DASH", dash, split, true, true, 0},
		{"nonweb alternative", dash, `{"id":"fixture","extractor_key":"Generic","url":"file:///local","protocol":"https"}`, true, true, 0},
		{"unsupported alternative", dash, `{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.ism","protocol":"ism","vcodec":"avc1","acodec":"mp4a"}`, true, true, 0},
		{"silent alternative", dash, `{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mp4","protocol":"https","vcodec":"avc1","acodec":"none"}`, true, true, 0},
	} {
		t.Run(row.name, func(t *testing.T) {
			_, ran := tools(t, map[string]string{"yt-dlp": `
IFS= read -r link
[ "$link" = 'https://page.example.test/watch?token=fake' ] || exit 3
case "$*" in
  *'protocol!*=http_dash_segments'*) ` + func() string {
				if row.second == "" {
					return "exit 1"
				}
				return "printf '%s\\n' '" + row.second + "'"
			}() + ` ;;
  *) printf '%s\n' '` + row.first + `' ;;
esac`})
			answer, err := ResolveLink(context.Background(), "https://page.example.test/watch?token=fake", &Encoder{Name: "hevc_vaapi"})
			if row.fail {
				if err != errDASH {
					t.Fatalf("want original DASH refusal; got %v", err)
				}
			} else if err != nil || answer.Info.first("video").Height != row.height {
				t.Fatalf("wrong choice: error %v", err)
			}
			calls := ran()
			want := 1
			if row.retry {
				want = 2
			}
			if len(calls) != want {
				t.Fatalf("got %d extractor calls; want %d", len(calls), want)
			}
			const original = "bv*[vcodec^=avc1][height<=1080]+ba[acodec^=mp4a]/b[vcodec^=avc1][height<=1080]/bv*[height<=2160]+ba/b"
			if !strings.Contains(calls[0], " -f "+original+" --batch-file -") {
				t.Fatal("the first format selection changed")
			}
			if row.retry && (strings.Count(calls[1], "[protocol!*=http_dash_segments]") != 6 ||
				strings.Count(calls[1], "[protocol~='^(https?|m3u8(_native)?)$']") != 6) {
				t.Fatal("not every video/audio choice excluded segmented DASH")
			}
			for _, call := range calls {
				if strings.Contains(call, "token=fake") {
					t.Fatal("the link appeared on argv")
				}
			}
		})
	}
}

// A malformed group must never turn an unknown or missing restriction into
// permission to forward an authentication cookie.
func TestLinkCookiesMalformedGroupsAndQuotedValues(t *testing.T) {
	const media = "https://media.example.test/a/v"
	tests := []struct {
		name, raw string
		names     []string
	}{
		{"quoted", `sid="test-only-link-cookie"; Domain=.example.test; Path=/a; Secure; Version=0`, []string{"sid"}},
		{"duplicate domain", "sid=" + linkCookieValue + "; Domain=media.example.test; Domain=.example.test; Path=/", nil},
		{"duplicate path", "sid=" + linkCookieValue + "; Domain=media.example.test; Path=/private; Path=/", nil},
		{"expired", "sid=" + linkCookieValue + "; Domain=media.example.test; Path=/; Expires=-9223372036854775808", nil},
		{"overflow expiry", "sid=" + linkCookieValue + "; Domain=media.example.test; Path=/; Expires=9223372036854775807", nil},
		{"malformed secure", "sid=" + linkCookieValue + "; Domain=media.example.test; Path=/; Secure=false", nil},
		{"malformed bare attribute", "sid=" + linkCookieValue + "; Domain=media.example.test; Path=/; Secu re", nil},
		{"literal trailing path space", "sid=" + linkCookieValue + "; Domain=media.example.test; Path=/a ", nil},
		{"missing path value", "sid=" + linkCookieValue + "; Domain=media.example.test; Path", nil},
		{"unscoped", "sid=" + linkCookieValue + "; Path=/", nil},
		{"injection", "sid=" + linkCookieValue + "; Domain=media.example.test; Path=/\r\nCookie: token", nil},
		{"malformed quotation", "sid=\"" + linkCookieValue + "; Domain=media.example.test; Path=/", nil},
		{"quoted fake attributes", `sid="x; Domain=media.example.test; Path=/; another=x"; Domain=media.example.test; Path=/`, nil},
		{"bad group then valid", "bad=x; Domain=unrelated.test; Path=/; sid=" + linkCookieValue + "; Domain=media.example.test; Path=/", []string{"sid"}},
	}
	for _, row := range tests {
		t.Run(row.name, func(t *testing.T) {
			w := onWeb(t, map[string]func(*http.Request) *http.Response{media: answer(200, "video")})
			path, get, _ := relaying(t, cookieMedia(t, media, row.raw), "")
			got := get("GET", path)
			if got.Code != 200 || len(w.asked) != 1 {
				t.Fatalf("media request failed: %d", got.Code)
			}
			expectLinkCookies(t, w.asked[0], row.names...)
			if row.name == "quoted" && w.asked[0].Header.Get("Cookie") != "sid="+linkCookieValue {
				t.Fatal("wire header still includes the extractor quoting")
			}
		})
	}
}

func TestLinkRetryQualityNoticeReachesPreparation(t *testing.T) {
	for _, row := range []struct {
		name, original, alternative, want string
	}{
		{"lower resolution", "2160", "720", "Using a non-DASH format: 720p instead of 2160p"},
		{"same resolution", "720", "720", ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			_, _ = tools(t, map[string]string{"yt-dlp": `
case "$*" in
  *'protocol!*=http_dash_segments'*) printf '%s\n' '{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mp4","protocol":"https","height":` + row.alternative + `,"vcodec":"avc1","acodec":"mp4a"}' ;;
  *) printf '%s\n' '{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mpd","protocol":"http_dash_segments","height":` + row.original + `,"vcodec":"avc1","acodec":"mp4a"}' ;;
esac`})
			l, err := ResolveLink(context.Background(), "https://page.example.test/w", nil)
			if err != nil {
				t.Fatal(err)
			}
			var notices []string
			p := &preparer{runtime: t.TempDir(), encoders: &Encoders{looked: true}}
			v, err := p.prepareFor(context.Background(), item{Kind: "url"}, &found{Link: l}, Target{}, 0, false, func(text string) { notices = append(notices, text) })
			if err != nil || v == nil {
				t.Fatalf("prepare failed: %v", err)
			}
			if row.want == "" {
				if len(notices) != 0 {
					t.Error("same quality produced a downgrade warning")
				}
			} else if len(notices) != 1 || notices[0] != row.want {
				t.Errorf("downgrade notice missing: %v", notices)
			}
		})
	}
}

func TestLinkCookieExtractorErrorsStayPrivate(t *testing.T) {
	for _, row := range []struct {
		name, output, stderr string
		code                 int
	}{
		{"failed with partial output", `{"cookies":"sid=` + linkCookieValue + `; Domain=media.example.test; Path=/"}`, "ERROR: refused " + linkCookieValue, 1},
		{"malformed partial output", `{"cookies":"sid=` + linkCookieValue, "ERROR: refused " + linkCookieValue, 1},
		{"cookie diagnostic", "", "ERROR: Cookie: sid=" + linkCookieValue, 1},
		{"malformed success", `{"cookies":"sid=` + linkCookieValue, "", 0},
	} {
		t.Run(row.name, func(t *testing.T) {
			_, _ = tools(t, map[string]string{"yt-dlp": "printf '%s\\n' '" + row.output + "'\nprintf '%s\\n' '" + row.stderr + "' >&2\nexit " + strconv.Itoa(row.code)})
			_, err := ResolveLink(context.Background(), "https://page.example.test/w", nil)
			if err == nil || strings.Contains(err.Error(), linkCookieValue) {
				t.Fatal("extractor failure exposed a cookie or was accepted")
			}
		})
	}
}

func TestLinkCookieValuesDoNotBecomeATitle(t *testing.T) {
	const media = "https://media.example.test/v"
	for _, row := range []struct {
		raw     string
		headers *py.Object
	}{
		{"sid=" + linkCookieValue + "; Domain=media.example.test; Path=/", nil},
		{"", headers("Cookie", "sid="+linkCookieValue)},
		{"sid=" + linkCookieValue + "; Domain=unrelated.test; Path=/", nil},
	} {
		o := py.NewObject().Set("url", media).Set("title", "video "+linkCookieValue).Set("cookies", row.raw).Set("http_headers", row.headers)
		l := linkOf(o, "")
		if l == nil || strings.Contains(l.Title, linkCookieValue) {
			t.Fatal("credentials survived in the title")
		}
	}
}

func TestLinkCookieExpiryIsCheckedForEachRequest(t *testing.T) {
	const media = "https://media.example.test/v"
	expiry := time.Unix(4102444800, 0)
	cookies := linkCookies("sid="+linkCookieValue+"; Domain=media.example.test; Path=/; Expires=4102444800", media).scoped
	for _, row := range []struct {
		now   time.Time
		count int
	}{
		{expiry.Add(-time.Second), 1},
		{expiry, 0},
		{expiry.Add(time.Second), 0},
	} {
		req, err := http.NewRequest("GET", media, nil)
		if err != nil {
			t.Fatal(err)
		}
		addLinkCookies(req, req.URL, cookies, row.now)
		if len(req.Cookies()) != row.count {
			t.Fatal("a cookie was used outside its expiry")
		}
	}
}

func TestLinkCookieMalformedMetadataDoesNotBecomeATitle(t *testing.T) {
	for _, row := range []struct {
		raw     string
		headers *py.Object
	}{
		{`sid="` + linkCookieValue + `; Domain=media.example.test`, nil},
		{"", headers("Cookie", `sid="`+linkCookieValue)},
	} {
		o := py.NewObject().Set("url", "https://media.example.test/v").Set("title", "video "+linkCookieValue).Set("cookies", row.raw).Set("http_headers", row.headers)
		l := linkOf(o, "")
		if l == nil || strings.Contains(l.Title, linkCookieValue) {
			t.Fatal("malformed credentials survived in the title")
		}
	}
}

func TestLinkRetryKeepsExistingPlayableHDRAndAudio(t *testing.T) {
	const found = `{"title":"Film","requested_formats":[{"url":"https://media.example.test/v.m3u8","protocol":"m3u8_native","width":3840,"height":2160,"fps":60,"dynamic_range":"HDR10","vcodec":"hevc","acodec":"none"},{"url":"https://media.example.test/a.m4a","protocol":"https","vcodec":"none","acodec":"mp4a.40.2"}],"formats":[{"url":"https://media.example.test/other.mpd","protocol":"http_dash_segments"}]}`
	_, ran := tools(t, map[string]string{"yt-dlp": "printf '%s\\n' '" + found + "'"})
	l, err := ResolveLink(context.Background(), "https://page.example.test/w", &Encoder{Name: "hevc_vaapi"})
	if err != nil {
		t.Fatal(err)
	}
	const original = "yt-dlp -j --no-playlist --no-warnings -f bv*[vcodec^=avc1][height<=1080]+ba[acodec^=mp4a]/b[vcodec^=avc1][height<=1080]/bv*[height<=2160]+ba/b --batch-file -"
	if calls := ran(); len(calls) != 1 || calls[0] != original {
		t.Fatal("a successful original video/audio selection was changed")
	}
	v, a := l.Info.first("video"), l.Info.first("audio")
	if l.qualityNotice != "" || len(l.Media) != 2 || l.Media[0].URL != "https://media.example.test/v.m3u8" || l.Media[1].URL != "https://media.example.test/a.m4a" ||
		v == nil || v.Codec != "hevc" || v.Width != 3840 || v.Height != 2160 || v.FPS != 60 || a == nil || a.Codec != "aac" {
		t.Fatal("the selected HDR picture and separate sound did not stay unchanged")
	}
}

// Both extraction attempts can handle different credentials. The final
// public title cannot echo a cookie from the discarded DASH selection.
func TestLinkRetryTitlesRemainPrivateAcrossSelections(t *testing.T) {
	const former = "discarded-dash-cookie"
	const later = "alternative-file-cookie"
	_, _ = tools(t, map[string]string{"yt-dlp": `
case "$*" in
  *'protocol!*=http_dash_segments'*) printf '%s\n' '{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mp4","protocol":"https","vcodec":"avc1","acodec":"mp4a","cookies":"next=` + later + `; Domain=media.example.test; Path=/","title":"Film ` + former + `"}' ;;
  *) printf '%s\n' '{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mpd","protocol":"http_dash_segments","vcodec":"avc1","acodec":"mp4a","cookies":"old=` + former + `; Domain=media.example.test; Path=/","title":"Film ` + later + `"}' ;;
esac`})
	l, err := ResolveLink(context.Background(), "https://page.example.test/w", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(l.Title, former) || strings.Contains(l.Title, later) {
		t.Fatal("a credential from one extraction remained in the final title")
	}
}

func TestLinkRetryReportsKnownHDRDowngrade(t *testing.T) {
	_, _ = tools(t, map[string]string{"yt-dlp": `
case "$*" in
  *'protocol!*=http_dash_segments'*) printf '%s\n' '{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mp4","protocol":"https","height":1080,"fps":30,"dynamic_range":"SDR","vcodec":"avc1","acodec":"mp4a"}' ;;
  *) printf '%s\n' '{"id":"fixture","extractor_key":"Generic","url":"https://media.example.test/v.mpd","protocol":"http_dash_segments","height":1080,"fps":30,"dynamic_range":"HDR10","vcodec":"avc1","acodec":"mp4a"}' ;;
esac`})
	l, err := ResolveLink(context.Background(), "https://page.example.test/w", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.qualityNotice != "Using a non-DASH format: SDR instead of HDR" {
		t.Fatal("known loss of HDR produced no quality notice")
	}
}

// yt-dlp's complete metadata includes other offered formats. Their credentials
// must be hidden from the title, but only the selected format's may be relayed.
func TestLinkCookieUnselectedMetadataStaysPrivate(t *testing.T) {
	const media = "https://media.example.test/selected.mp4"
	const otherCookie = "offered-format-private"
	const rawCookie = "offered-header-private"
	const nestedCookie = "nested-download-private"
	o := py.NewObject().Set("title", "Film "+otherCookie+" "+rawCookie+" "+nestedCookie).
		Set("url", media).Set("protocol", "https").
		Set("formats", []any{
			py.NewObject().Set("url", "https://media.example.test/other.mp4").
				Set("cookies", "unused="+otherCookie+"; Domain=media.example.test; Path=/"),
			py.NewObject().Set("http_headers", headers("Cookie", "unused="+rawCookie)),
		}).Set("requested_downloads", []any{
		py.NewObject().Set("formats", []any{
			py.NewObject().Set("cookies", "unused="+nestedCookie+"; Domain=media.example.test; Path=/"),
		}),
	})
	l := linkOf(o, "")
	if l == nil || strings.Contains(l.Title, otherCookie) || strings.Contains(l.Title, rawCookie) || strings.Contains(l.Title, nestedCookie) {
		t.Fatal("unselected metadata credential escaped in the title")
	}
	w := onWeb(t, map[string]func(*http.Request) *http.Response{media: answer(200, "film")})
	path, get, _ := relaying(t, l.Media[0], "")
	if got := get("GET", path); got.Code != 200 || len(w.asked) != 1 {
		t.Fatal("selected stream request failed")
	}
	expectLinkCookies(t, w.asked[0])
}

func TestLinkCookieAmbiguousAttributeTitleFailsClosed(t *testing.T) {
	for _, row := range []struct{ name, field string }{
		{"orphan reserved name", "Path=" + linkCookieValue + "; Domain=media.example.test; Path=/"},
		{"duplicate attribute", "session=allowed; Domain=media.example.test; Path=/; Domain=" + linkCookieValue},
		{"malformed attribute", "session=allowed; Domain=media.example.test; Path=" + linkCookieValue},
	} {
		t.Run(row.name, func(t *testing.T) {
			o := py.NewObject().Set("url", "https://media.example.test/v").
				Set("title", "Film "+linkCookieValue).Set("cookies", row.field)
			l := linkOf(o, "")
			if l == nil || strings.Contains(l.Title, linkCookieValue) {
				t.Fatal("ambiguous or malformed cookie attribute escaped in the title")
			}
		})
	}
}

func TestLinkCookieEscapedValuesDoNotBecomeATitle(t *testing.T) {
	const value = "review=only"
	for _, title := range []string{
		"Film review%3donly",
		"Film review%3D%6f%6E%6c%79",
		"Film 100% progress review%3donly",
	} {
		o := py.NewObject().Set("url", "https://media.example.test/v").
			Set("title", title).Set("cookies", "session="+value+"; Domain=media.example.test; Path=/; prefix=review; Domain=media.example.test; Path=/")
		l := linkOf(o, "")
		if l == nil || l.Title != "link" {
			t.Fatal("encoded credential escaped in the title")
		}
	}
}

func TestLinkRetryRejectsDifferentMediaIdentity(t *testing.T) {
	for _, row := range []struct {
		name, first, second string
		fail                bool
	}{
		{"same identity", `"id":"one","extractor_key":"Generic","is_live":false,"live_status":"not_live"`, `"id":"one","extractor_key":"Generic","is_live":false,"live_status":"not_live"`, false},
		{"id changes", `"id":"one","extractor_key":"Generic"`, `"id":"two","extractor_key":"Generic"`, true},
		{"extractor changes", `"id":"one","extractor_key":"Generic"`, `"id":"one","extractor_key":"Youtube"`, true},
		{"same extractor name fallback", `"id":"one","extractor":"generic"`, `"id":"one","extractor":"generic"`, false},
		{"extractor name fallback", `"id":"one","extractor":"generic"`, `"id":"one","extractor":"youtube"`, true},
		{"live changes", `"id":"one","extractor_key":"Generic","is_live":true`, `"id":"one","extractor_key":"Generic","is_live":false`, true},
		{"live status changes", `"id":"one","extractor_key":"Generic","live_status":"was_live"`, `"id":"one","extractor_key":"Generic","live_status":"not_live"`, true},
		{"both without identity", `"title":"Film"`, `"title":"Film"`, true},
		{"both without ID", `"extractor_key":"Generic"`, `"extractor_key":"Generic"`, true},
		{"both without extractor", `"id":"one"`, `"id":"one"`, true},
		{"both blank ID", `"id":" ","extractor_key":"Generic"`, `"id":" ","extractor_key":"Generic"`, true},
		{"both blank extractor", `"id":"one","extractor_key":" "`, `"id":"one","extractor_key":" "`, true},
		{"missing identity", `"id":"one","extractor_key":"Generic"`, `"extractor_key":"Generic"`, true},
		{"malformed numeric identity", `"id":1,"extractor_key":"Generic"`, `"id":2,"extractor_key":"Generic"`, true},
		{"malformed live identity", `"id":"one","extractor_key":"Generic","is_live":"false"`, `"id":"one","extractor_key":"Generic","is_live":"true"`, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			_, _ = tools(t, map[string]string{"yt-dlp": `
case "$*" in
  *'protocol!*=http_dash_segments'*) printf '%s\n' '{` + row.second + `,"url":"https://media.example.test/v.mp4","protocol":"https","vcodec":"avc1","acodec":"mp4a"}' ;;
  *) printf '%s\n' '{` + row.first + `,"url":"https://media.example.test/v.mpd","protocol":"http_dash_segments","vcodec":"avc1","acodec":"mp4a"}' ;;
esac`})
			_, err := ResolveLink(context.Background(), "https://page.example.test/dynamic", nil)
			if row.fail && err != errDASH || !row.fail && err != nil {
				t.Fatalf("media identity gate: got %v, mismatch=%v", err, row.fail)
			}
		})
	}
}

func TestLinkCookiesWireValues(t *testing.T) {
	const media = "https://media.example.test/a/v"
	for _, tc := range []struct{ name, encoded, want string }{
		{"cdn", `hdntl="exp=1700000000~acl=/*~hmac=abcdef"`, "hdntl=exp=1700000000~acl=/*~hmac=abcdef"},
		{"comma", `pref="a\054b"`, "pref=a,b"},
		{"UTF-8 bytes", `x="\303\251t\303\251"`, "x=\xc3\xa9t\xc3\xa9"},
		{"single byte", `x="\351"`, "x=\xe9"},
		{"high byte", `x="\200"`, "x=\x80"},
		{"space", `pref="a b"`, "pref=a b"},
		{"literal quotes", `pref="\"abc\""`, `pref="abc"`},
		{"backslash", `pref="a\\b"`, `pref=a\b`},
		{"single escape", `pref="a\xb"`, "pref=axb"},
		{"two", `a="1\0542"; Domain=.example.test; Path=/; b="x=y"`, "a=1,2; b=x=y"},
		{"no delimiter", `pref="a\073b"`, ""},
		{"no CR", `pref="a\015b"`, ""},
		{"no LF", `pref="a\012b"`, ""},
		{"no zero", `pref="a\000b"`, ""},
		{"no delete", `pref="a\177b"`, ""},
		{"no trailing text", `pref="ok"x`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := onWeb(t, map[string]func(*http.Request) *http.Response{media: answer(200, "video")})
			path, get, _ := relaying(t, cookieMedia(t, media, tc.encoded+"; Domain=.example.test; Path=/"), "")
			if get("GET", path).Code != 200 || len(w.asked) != 1 {
				t.Fatal("expected one successful request")
			}
			if got := w.asked[0].Header.Values("Cookie"); len(got) > 1 || w.asked[0].Header.Get("Cookie") != tc.want {
				t.Fatal("relay did not send the exact decoded cookie header")
			}
		})
	}
}

func TestLinkCookieTitleThreshold(t *testing.T) {
	for _, tc := range []struct{ name, cookies, title, want string }{
		{"digit", "GPS=1", "The Queen, episode 1", "The Queen, episode 1"},
		{"language", "lang=en", "The Queen, episode 1", "The Queen, episode 1"},
		{"encoded", "lang=en", "The Que%65n", "The Que%65n"},
		{"seven", "city=Toronto", "Toronto", "Toronto"},
		{"unicode preference", `city="الرياض"`, "الرياض", "الرياض"},
		{"eight", "id=abcd1234", "show abcd1234", "show …"},
		{"decoded", `sid="abcd\054123"`, "show abcd,123", "show …"},
		{"short octal", `pref="a\054b"`, "a,b", "a,b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := linkOf(py.NewObject().Set("title", tc.title).Set("url", "https://media.example.test/v").Set("cookies", tc.cookies+"; Domain=.example.test; Path=/"), "")
			if l == nil || l.Title != tc.want {
				t.Fatal("title did not protect long credentials while retaining ordinary short text")
			}
		})
	}
}

func TestLinkCookieMalformedTitleUsesPage(t *testing.T) {
	const page = "https://page.example.test/film?private=query"
	_, _ = tools(t, map[string]string{"yt-dlp": `printf '%s\n' '{"url":"https://media.example.test/v","title":"untrusted","cookies":"bad; Domain=.example.test"}'`})
	l, err := ResolveLink(context.Background(), page, nil)
	if err != nil || l.Title != "page.example.test/film" {
		t.Fatal("malformed cookie metadata should use the query-free page title")
	}
}

func TestLinkCookieSignInAdviceSurvives(t *testing.T) {
	const why = "Sign in to confirm you're not a bot. Use --cookies-from-browser or --cookies for the authentication"
	_, _ = tools(t, map[string]string{"yt-dlp": `echo "ERROR: ` + why + `" >&2; exit 1`})
	_, err := ResolveLink(context.Background(), "https://page.example.test/w", nil)
	if err == nil || err.Error() != why {
		t.Fatal("the extractor's sign-in instructions were hidden")
	}
}
