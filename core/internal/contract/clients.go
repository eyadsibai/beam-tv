//go:build linux || darwin

package contract

import "strings"

// What Rimokon's clients are given in their contract tests: the web remote, its page for a guest, the browser
// extension, MCP, the media keys (MPRIS) and the sleep timers. The lists are the same for all of them. What a
// client may do isn't: each link says who takes it, so that a rule that changes in one of them shows here.

// Private is a part of everything private that a client is given. It's never in a command's words, which any
// program on the computer can read, nor in the log.
const Private = "s3cret"

// ClientLink is a link, and the clients that take it. The others run nothing.
type ClientLink struct {
	Link      string
	Send      bool // rimokon web's POST /cast: the extension's and the send page's
	Page      bool // Play link on the web remote
	Extension bool // what the extension sends for a right-click
	MCP       bool // the cast tool
	MPRIS     bool // OpenUri: a file too, as a desktop's player gives it. rimokon cast then checks it
}

var ClientLinks = []ClientLink{
	{"https://example.com/v.mp4?token=" + Private, true, true, true, true, true},
	{"https://me:" + Private + "@example.com/v.mp4", true, true, true, true, true},
	{"https://example.com/a%20b?x=1&y=2", true, true, true, true, true},
	{"HTTPS://EXAMPLE.COM/v.mp4", true, true, true, true, false},
	{" https://example.com/v.mp4", false, true, true, false, false},

	{"", false, false, false, false, false},
	{"-x", false, false, false, false, false},
	{"--help", false, false, false, false, false},
	{"example.com/v.mp4", false, false, false, false, false},
	{"javascript:alert(1)", false, false, false, false, false},
	{"data:text/html,x", false, false, false, false, false},
	{"ftp://example.com/v.mp4", false, false, false, false, false},
	{"file://relative.mkv", false, false, false, false, false},
	{"file:///etc/passwd", false, false, false, false, true},
	{"/etc/passwd", false, false, false, false, true},

	{"https://", false, false, false, false, true},
	{"http://[::1", false, true, false, true, true},
	{"https://a b", false, false, false, false, true},
	{"https://example.com/a b", false, false, true, false, true},
	{"https://a.example\nhttps://b.example", false, false, true, false, false},
	{"https://a.example\u2028b", false, false, false, false, true},
	{"https://a.example/\x01", false, true, true, false, true},
	{"http://x\uff0fy/", false, true, false, true, true}, // a slash's look-alike
}

// YouTubeLink is a link that may be YouTube's: who gives it a start time, and whether MCP plays it as a video.
type YouTubeLink struct {
	Link  string
	Start bool // the extension and rimokon web
	MCP   bool // the youtube_play tool
}

var YouTubeLinks = []YouTubeLink{
	{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", true, true},
	{"https://youtu.be/dQw4w9WgXcQ", true, true},
	{"HTTPS://M.YOUTUBE.COM/watch?v=dQw4w9WgXcQ", true, true},
	{"http://youtube.com/watch?v=dQw4w9WgXcQ", true, false},
	{"https://a.b.youtube.com/watch?v=dQw4w9WgXcQ", true, false},
	{"https://youtube.com", false, false},
	{"https://youtube.com:443/watch?v=dQw4w9WgXcQ", false, false},
	{"https://notyoutube.com/watch?v=dQw4w9WgXcQ", false, false},
	{"https://youtube.com.evil.example/watch?v=dQw4w9WgXcQ", false, false},
	{"https://youtube.com@evil.example/watch?v=dQw4w9WgXcQ", false, false},
	{"https://evil.example/youtube.com/watch?v=dQw4w9WgXcQ", false, false},
}

// NotVideoIDs are what no client takes for a YouTube video's id.
var NotVideoIDs = []string{"", "short", "--help", "dQw4w9WgXcQx", "dQw4w9WgXc!", "dQw4w9WgXc\n", "dQw4w9WgXcQ\n",
	"dQw4w9WgXc\u00e9", "dQw4w9 WgXc"}

// NotTVs are names of no TV, where one called tv is set up: the start of its name isn't it.
func NotTVs(tv string) []string {
	return []string{"garage", tv[:3], strings.ToUpper(tv), tv + " ", tv + "2", "-t", "--help", "../" + tv, tv + ";x", "=" + tv}
}

// NotKeys are what somebody without key could send for it: rimokon web's, a guest's, a sleep timer's.
func NotKeys(key string) []string {
	return []string{"wrong", key[1:], key[:len(key)-1], key + "0", strings.ToUpper(key) + "x", "../" + key}
}

// ControlLines are texts that no client types or searches for: more than one line, or a control character.
var ControlLines = []string{"a\nb", "a\rb", "a\tb", "a\x00b", "a\x1b[A", "a\x7f"}

// PrivateTexts are what's typed or searched for.
var PrivateTexts = []string{Private, Private + " part two", "\u00e9t\u00e9 " + Private, "'" + Private + "; $(x)"}

// OtherSites are the origins of pages that have no business with rimokon web, whatever they send with it.
var OtherSites = []string{"https://evil.example", "null", "http://chrome-extension.example", "chrome-extension://a/b",
	"http://127.0.0.1", "https://example.com"}
