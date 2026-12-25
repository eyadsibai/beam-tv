//go:build linux || darwin

package lg

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

const lastVideo = "dQw4w9WgXcQ"
const lastPlayUsage = "lgtv: usage: rimokon tv youtube <url|id> | --stdin\n"

func TestLGLocal_HelpAndHost(t *testing.T) {
	h := newTV(t)
	commands := strings.Fields("app apps cast close devmode foreground gridtype host input key mute notify on open pair peek pipe play remote screen shot status type vol youtube ytsearch")
	for _, args := range [][]string{{"tv"}, {"tv", "--help"}, {"tv", "-h"}, {"tv", "help"}} {
		p := h.Home.Beam(args...)
		if p.Code != 0 || p.Err != "" || !strings.HasPrefix(p.Out, "rimokon tv ") {
			t.Fatalf("%v help: %d %q %q", args, p.Code, p.Out, p.Err)
		}
		for _, cmd := range commands {
			if !strings.Contains(p.Out, "  rimokon tv "+cmd) {
				t.Errorf("%v help lacks %s", args, cmd)
			}
		}
	}
	for _, arg := range []string{"frob", "--json"} {
		h.Home.Beam("tv", arg).Want(1, "", "lgtv: unknown command '"+arg+"'; see: rimokon tv --help\n")
	}
	h.Home.Beam("tv", "host").Want(0, h.host+"\n", "")
	h.with("LGTV_HOST=127.0.0.9").Home.Beam("tv", "host").Want(0, "127.0.0.9\n", "")
	h.sim.Set(to{"power": "off"})
	h.Home.Beam("tv", "host").Want(0, h.host+"\n", "")
}

func TestLGLocal_YouTubeUsageAndOff(t *testing.T) {
	h := newTV(t)
	for _, cmd := range []string{"youtube", "yt"} {
		for _, args := range [][]string{{"tv", cmd}, {"tv", cmd, lastVideo, lastVideo}, {"tv", cmd, "--stdin", lastVideo}} {
			h.Home.Beam(args...).Want(1, "", lastPlayUsage)
		}
	}
	const badLink = "lgtv: can't find a YouTube video id in the link\n"
	h.Home.Beam("tv", "youtube", "https://example.com/secret?token=abc").Want(1, "", badLink)
	h.input("https://example.com/secret?token=abc\n").Home.Beam("tv", "youtube", "--stdin").Want(1, "", badLink)
	h.Home.Beam("tv", "youtube", "--stdin").Want(1, "", "lgtv: nothing came on stdin\n")
	h.sim.Set(to{"power": "off"})
	h.Home.Beam("tv", "youtube", "https://youtu.be/"+lastVideo).Want(1, "", notOn)
	h.Home.Beam("tv", "youtube", lastVideo).Want(1, "", notOn)
	h.input("https://www.youtube.com/watch?v="+lastVideo+"&t=1\n").Home.Beam("tv", "youtube", "--stdin").Want(1, "", notOn)
}

func TestLGLocal_ListedYouTubeSearch(t *testing.T) {
	h := newTV(t)
	h.Stub("yt-dlp", `printf '%s\n' "$@" > "$HOME/yt-argv"
cat > "$HOME/yt-input"
printf '%s\n' '{"entries":[{"id":"aaaaaaaaaaa","title":"Cats","channel":"Chan","duration":61,"live_status":"not_live","view_count":10},{"id":"bbbbbbbbbbb","title":"Café live","channel":null,"duration":null,"live_status":"is_live"},{"title":"no id"}]}'`)
	const out = `{"id": "aaaaaaaaaaa", "title": "Cats", "channel": "Chan", "duration": 61, "live": false, "views": 10}` + "\n" +
		`{"id": "bbbbbbbbbbb", "title": "Café live", "channel": "", "duration": null, "live": true, "views": null}` + "\n"
	h.Home.Beam("tv", "ytsearch", "cats", "and   dogs").Want(0, out, "")
	if got := h.read("yt-argv"); got != "--flat-playlist\n-J\n--no-warnings\n--config-locations\n-\n" {
		t.Errorf("yt-dlp argv = %q", got)
	}
	if got := h.read("yt-input"); got != "'ytsearch15:cats and dogs'\n" {
		t.Errorf("yt-dlp stdin = %q", got)
	}
	h.input("cats #shorts\n").Home.Beam("tv", "ytsearch", "--stdin").Want(0, out, "")
	if got := h.read("yt-input"); got != "'ytsearch15:cats #shorts'\n" {
		t.Errorf("yt-dlp stdin = %q", got)
	}
}

func TestLGLocal_ListedSearchErrors(t *testing.T) {
	h := newTV(t)
	h.Stub("yt-dlp", `cat >/dev/null
printf '%s\n' 'WARNING: something' 'ERROR: no results for cats at https://www.youtube.com/results?q=cats' >&2
exit 1`)
	h.Home.Beam("tv", "ytsearch", "cats").Want(1, "", "lgtv: ERROR: no results for the search at the link\n")
	h.Stub("yt-dlp", `cat >/dev/null
printf '%s\n' 'ERROR: no results for Cats https://example.test/?t=SeCrEt9 at https://www.youtube.com/results?search_query=cats&sp=SeCrEt9' >&2
exit 1`)
	for _, c := range []struct{ query, msg string }{{"cats https://example.test/?t=SeCrEt9", "the search at the link"}, {"cats", "the search the link at the link"}, {"https", "Cats the link at the link"}, {"a", "Cats the link at the link"}} {
		h.Home.Beam("tv", "ytsearch", c.query).Want(1, "", "lgtv: ERROR: no results for "+c.msg+"\n")
	}
	h.Home.Beam("tv", "ytsearch").Want(1, "", "lgtv: usage: rimokon tv ytsearch [--on-tv] <query> | --stdin\n")
	h.input("\n").Home.Beam("tv", "ytsearch", "--stdin").Want(1, "", "lgtv: nothing came on stdin\n")
}

func TestLGLocal_CastDispatch(t *testing.T) {
	h := newTV(t)
	h.Stub("cast", `printf "['%s', '%s', '%s']\n" "$@"; exit 3`)
	h.Home.Beam("tv", "cast", "a.mp4", "https://example.com/b.mkv").Want(3, "['play', 'a.mp4', 'https://example.com/b.mkv']\n", "")
	h.Home.Beam("tv", "cast").Want(1, "", "lgtv: usage: rimokon tv cast <file|dir|url>...   (see: cast --help)\n")
	must(t, os.Remove(h.Path("bin", "cast")))
	h.Home.Beam("tv", "cast", "a.mp4").Want(1, "", "lgtv: can't run cast, Rimokon's player (No such file or directory); is Rimokon installed? (see: rimokon doctor)\n")
}

func TestLGLocal_DevModeToken(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"tv", "devmode"}, {"tv", "devmode", "renew"}, {"tv", "devmode", "status"}} {
		h.Home.Beam(args...).Want(1, "", screenDevNoToken)
	}
	h.Home.Beam("tv", "devmode", "--quiet").Want(0, "", "")
	h.Home.Beam("tv", "devmode", "renew", "--quiet").Want(0, "", "")
	const unreach = `lgtv: couldn't reach developer\.lge\.com \(.+\)\n`
	// The environment token also works with no saved token at all.
	h.with("LGTV_DEVMODE_TOKEN="+screenDevToken).Home.Beam("tv", "devmode", "status").WantMatch(1, "", unreach)
	h.Home.Beam("tv", "devmode", "set", screenDevToken).WantMatch(1, "", unreach)
	file := screenDevTokenFile("living")
	if got := h.read(file); got != screenDevToken+"\n" {
		t.Error("devmode set didn't save the token")
	}
	info, err := os.Stat(h.Path(file))
	must(t, err)
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("token file mode = %o", got)
	}
	h.Home.Beam("tv", "devmode", "status").WantMatch(1, "", unreach)
	h.sim.Set(to{"devmode_token": screenDevToken})
	h.devmode().with("LGTV_DEVMODE_TOKEN="+screenDevToken).Home.Beam("tv", "devmode", "status").Want(0, screenDevStatus, "")
	h.wantDevMode(1, 0)
	h.devmode().with("LGTV_DEVMODE_TOKEN="+screenDevToken).Home.Beam("tv", "devmode", "renew").Want(0, screenDevRenewed, "")
	h.wantDevMode(2, 1)
	h.devmode().with("LGTV_DEVMODE_TOKEN=otherToken123").Home.Beam("tv", "devmode", "status").Want(1, "", screenDevRefused)
}

func TestLGLocal_DevModeBadUsage(t *testing.T) {
	h := newTV(t)
	for _, tok := range []string{"short", "has space in it", "semi;colon;s"} {
		h.Home.Beam("tv", "devmode", "set", tok).Want(1, "", "lgtv: that doesn't look like an LG Developer Mode sessionToken\n")
	}
	for _, args := range [][]string{{"tv", "devmode", "set"}, {"tv", "devmode", "set", strings.Repeat("a", 10), strings.Repeat("b", 10)}} {
		h.Home.Beam(args...).Want(1, "", "lgtv: usage: rimokon tv devmode set <sessionToken>\n")
	}
	h.Home.Beam("tv", "devmode", "frob").Want(1, "", "lgtv: usage: rimokon tv devmode [renew [--quiet] | status | fetch | set <token> | gui | install moonlight]\n")
	if _, err := os.Stat(h.Path(screenDevTokenFile("living"))); !os.IsNotExist(err) {
		t.Errorf("invalid token was saved: %v", err)
	}
}

func TestLGLocal_DevModeFetchMissingDevices(t *testing.T) {
	h := newTV(t)
	const nova = ".webos/ose/novacom-devices.json"
	path := h.Path(nova)
	h.Home.Beam("tv", "devmode", "fetch").Want(1, "", fmt.Sprintf("lgtv: no webOS Dev Manager devices in %s; "+
		"add the TV in `rimokon tv devmode gui` first, or pass the token directly with `rimokon tv devmode set <token>`\n", path))
	must(t, os.MkdirAll(h.Path(".webos", "ose"), 0o700))
	h.File(nova, "[]", 0o600)
	h.Home.Beam("tv", "devmode", "fetch").Want(1, "", "lgtv: "+path+" has no devices\n")
	h.File(nova, fmt.Sprintf(`[{"name":"tv","host":%q,"port":9922}]`, h.host), 0o600)
	h.Home.Beam("tv", "devmode", "fetch").Want(1, "", "lgtv: device 'tv' in "+path+" has no SSH privateKey\n")
	h.File(nova, fmt.Sprintf(`[{"name":"tv","host":%q,"privateKey":{"openSsh":"tv_key"}}]`, h.host), 0o600)
	h.Home.Beam("tv", "devmode", "fetch").Want(1, "", "lgtv: SSH key "+h.Path(".ssh", "tv_key")+" not found\n")
}

func TestLGLocal_DevModeFetchSSH(t *testing.T) {
	h := newTV(t)
	const nova = ".webos/ose/novacom-devices.json"
	must(t, os.MkdirAll(h.Path(".webos", "ose"), 0o700))
	h.File("tv_key", "KEY", 0o600)
	h.File(nova, fmt.Sprintf(`[{"name":"tv","host":%q,"privateKey":{"openSsh":%q}}]`, h.host, h.Path("tv_key")), 0o600)
	h.Stub("ssh", `printf '%s\n' "$@" > "$HOME/ssh-argv"; printf '%s\n' '`+screenDevToken+`'`)
	h.Home.Beam("tv", "devmode", "fetch").WantMatch(1, "", `lgtv: couldn't reach developer\.lge\.com \(.+\)\n`)
	if got := h.read(screenDevTokenFile("living")); got != screenDevToken+"\n" {
		t.Error("devmode fetch did not save the token")
	}
	args := strings.Split(strings.TrimSuffix(h.read("ssh-argv"), "\n"), "\n")
	var opts []string
	for i, arg := range args {
		if arg == "-o" && i+1 < len(args) {
			opts = append(opts, args[i+1])
		}
	}
	ignore := slices.IndexFunc(opts, func(o string) bool { return strings.HasPrefix(o, "IgnoreUnknown=") })
	if ignore < 0 {
		t.Fatalf("IgnoreUnknown missing: %q", opts)
	}
	for _, name := range []string{"RequiredRSASize", "PubkeyAcceptedAlgorithms", "PubkeyAcceptedKeyTypes"} {
		if !slices.Contains(strings.Split(strings.TrimPrefix(opts[ignore], "IgnoreUnknown="), ","), name) || slices.IndexFunc(opts, func(o string) bool { return strings.HasPrefix(o, name+"=") }) <= ignore {
			t.Errorf("SSH option %s must be ignored before use: %q", name, opts)
		}
	}
	if !slices.Contains(opts, "PubkeyAcceptedKeyTypes=+ssh-rsa") || len(args) < 2 || !slices.Equal(args[len(args)-2:], []string{"prisoner@" + h.host, "cat /var/luna/preferences/devmode_enabled"}) {
		t.Errorf("ssh argv = %q", args)
	}
}
