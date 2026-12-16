//go:build linux || darwin

package dlna

import (
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// beam status: the TV is on while its player answers (many TVs answer volume only while
// playing), the app is the player's state, the volume as the TV says it
func TestStatus(t *testing.T) {
	t.Parallel()
	tv := newRenderer(t)
	h := newHome(t, tv.host)
	h.Beam("status").Want(0, "power:   Active\napp:     stopped\nvolume:  21\n", "")
	tv.took(t, "GetTransportInfo", "GetVolume")
	tv.set("PAUSED_PLAYBACK", "")
	h.Beam("tv", "status").Want(0, "power:   Active\napp:     paused_playback\nvolume:  ?\n", "")
	tv.took(t, "GetTransportInfo", "GetVolume")
	goDid(t, h, "beam status", "beam tv status")
}

// A TV that doesn't answer: beam status says nothing of it, and exits 0; beam tv status exits 1
func TestStatus_NoAnswer(t *testing.T) {
	t.Parallel()
	h := newHome(t, contract.Loopback(t, 1900))
	h.Beam("status").Want(0, "", "")
	h.Beam("tv", "status").Want(1, "", "")
	goDid(t, h, "beam status", "beam tv status")
}

func TestVolume(t *testing.T) {
	t.Parallel()
	tv := newRenderer(t)
	h := newHome(t, tv.host)
	h.Beam("vol").Want(0, "21\n", "")
	tv.took(t, "GetVolume")
	h.Beam("volume", "30").Want(0, "", "")
	tv.took(t, "SetVolume DesiredVolume=30")
	h.Beam("tv", "vol", "130").Want(0, "", "") // held to 100
	tv.took(t, "SetVolume DesiredVolume=100")
	h.Beam("mute").Want(0, "", "")
	tv.took(t, "SetMute DesiredMute=1")
	h.Beam("unmute").Want(0, "", "")
	tv.took(t, "SetMute DesiredMute=0")
	h.Beam("tv", "mute").Want(0, "", "")
	tv.took(t, "SetMute DesiredMute=1")
	tv.set("STOPPED", "")
	h.Beam("vol").Want(0, "?\n", "")
	tv.took(t, "GetVolume")
	goDid(t, h, "beam vol", "beam volume 30", "beam tv vol 130", "beam mute", "beam unmute", "beam tv mute",
		"beam vol")
	logLine(t, h, `beam(?:-core)? INFO \[\d+\] volume: exit 0 in \S+`)
}

// What the dlna tool doesn't take (up, down, two numbers) is its usage, on stdout, exit 2
func TestVolume_NotANumber(t *testing.T) {
	t.Parallel()
	tv := newRenderer(t)
	h := newHome(t, tv.host)
	usage := contract.Golden(t, "dlna-usage.txt")
	for _, args := range [][]string{{"vol", "up"}, {"vol", "down"}, {"vol", "5", "6"}, {"vol", "-3"}} {
		h.Beam(args...).Want(2, usage, "")
	}
	tv.took(t)
	goDid(t, h, "beam vol up", "beam vol down", "beam vol 5 6", "beam vol -3")
}

func TestNoAnswer(t *testing.T) {
	t.Parallel()
	host := contract.Loopback(t, 1900)
	h := newHome(t, host)
	why := "dlna: " + host + " didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n" +
		"probably dropping the reply. Fix it once with:  beam firewall\n"
	h.Beam("vol").Want(1, "", why)
	h.Beam("mute").Want(1, "", why)
	goDid(t, h, "beam vol", "beam mute")
	logLine(t, h, `beam(?:-core)? ERROR \[\d+\] mute: exit 1 in \S+(?:: .*)?`) // (bash: the dlna tool said why, on stderr only)
}

// beam tv host: its address, or CAST_HOST's
func TestHost(t *testing.T) {
	t.Parallel()
	h := newHome(t, "127.0.0.9")
	h.Beam("tv", "host").Want(0, "127.0.0.9\n", "")
	h.With("CAST_HOST=127.0.0.10").Beam("tv", "host").Want(0, "127.0.0.10\n", "")
	goDid(t, h, "beam tv host", "beam tv host")
}

// With no address, every command of the TV's says where to put one, before anything else
func TestNoAddress(t *testing.T) {
	t.Parallel()
	h := newHome(t, "")
	want := "beam: set BEAM_TV_HOST=<tv ip> in " + h.Path("config/beam/config") + " (or run: beam setup)\n"
	for _, args := range [][]string{{"vol"}, {"mute"}, {"tv", "host"}, {"tv", "status"}, {"on"}, {"tv", "dance"}} {
		h.Beam(args...).Want(1, "", want)
	}
	h.Beam("status").Want(1, "", want) // (die, in a function beam status's || doesn't reach)
	h.With("CAST_HOST=127.0.0.10").Beam("tv", "host").Want(0, "127.0.0.10\n", "")
	goDid(t, h, "beam vol", "beam mute", "beam tv host", "beam tv status", "beam on", "beam tv dance", "beam status",
		"beam tv host")
}

// The rest is beam cast's, vol's and mute's to say, without asking the TV
func TestCastingOnly(t *testing.T) {
	t.Parallel()
	tv := newRenderer(t)
	h := newHome(t, tv.host)
	var runs []string
	for _, args := range [][]string{{"on"}, {"off"}, {"tv", "on"}, {"tv", "off"}, {"app", "netflix"},
		{"key", "UP"}, {"notify", "hi"}, {"play"}, {"pause"}, {"input", "2"}, {"open", "https://example.com"},
		{"youtube", "dQw4w9WgXcQ"}, {"shot"}, {"pair"}, {"tv", "dance"}, {"tv", "apps"}, {"close", "netflix"},
		{"type", "hi"}} {
		verb := args[0]
		if verb == "tv" {
			verb = args[1]
		}
		h.Beam(args...).Want(1, "", "beam: box is set up for casting only (kind dlna): beam cast, vol, mute work; '"+
			verb+"' doesn't\n")
		runs = append(runs, "beam "+strings.Join(args, " "))
	}
	tv.took(t)
	goDid(t, h, runs...)
	// The word typed is the user's own: the log has … for it
	logLine(t, h, `beam(?:-core)? ERROR \[\d+\] type: exit 1 in \S+: box is set up for casting only \(kind dlna\): beam cast, `+
		`vol, mute work; '…' doesn't`)
	logLine(t, h, `beam(?:-core)? ERROR \[\d+\] tv apps: exit 1 in \S+: box is set up for casting only \(kind dlna\): beam cast, `+
		`vol, mute work; '…' doesn't`)
	logLine(t, h, `beam(?:-core)? ERROR \[\d+\] tv: exit 1 in \S+: box is set up for casting only \(kind dlna\): beam cast, `+
		`vol, mute work; '…' doesn't`)
}

// beam tv alone is the TV's function with no command
func TestCastingOnly_NoCommand(t *testing.T) {
	t.Parallel()
	h := newHome(t, "127.0.0.9")
	h.Beam("tv").Want(1, "", "beam: box is set up for casting only (kind dlna): beam cast, vol, mute work; '' doesn't\n")
	goDid(t, h, "beam tv")
}

func TestAppsAll(t *testing.T) {
	t.Parallel()
	h := newHome(t, "127.0.0.9")
	h.Beam("apps", "--all").Want(2, "", "beam: the box (dlna) can't list its apps\n")
	h.Beam("apps", "--all", "--json").Want(2, "", "beam: the box (dlna) can't list its apps\n")
	goDid(t, h, "beam apps --all", "beam apps --all --json")
}

// beam status --json: the TV's half as beam status has it, a volume it doesn't say is null
func TestStatusJSON(t *testing.T) {
	t.Parallel()
	tv := newRenderer(t)
	h := newHome(t, tv.host)
	h.Beam("status", "--json").Want(0, statusJSON(t, "status-stopped.json", tv.host), "")
	tv.set("PLAYING", "")
	h.Beam("status", "--json").Want(0, statusJSON(t, "status-playing.json", tv.host), "")
	goDid(t, h, "beam status --json", "beam status --json")
}

// beam status --json for a TV that doesn't answer: it isn't reachable. A test of its own, as
// each test may have 127.0.0.1 only once (on macOS it's the one loopback address).
func TestStatusJSON_Unreachable(t *testing.T) {
	t.Parallel()
	off := contract.Loopback(t, 1900)
	h := newHome(t, off)
	h.Beam("status", "--json").Want(0, statusJSON(t, "status-off.json", off), "")
	goDid(t, h, "beam status --json")
}

func statusJSON(t *testing.T, name, host string) string {
	t.Helper()
	return strings.ReplaceAll(contract.Golden(t, name), "HOST", host)
}

// A TV that answers its player's state but not its volume (many do, unless they're playing):
// it answers all the same, with nothing after volume
func TestStatus_NoVolume(t *testing.T) {
	t.Parallel()
	tv := newRenderer(t)
	h := newHome(t, tv.host)
	tv.refuses("GetVolume")
	h.Beam("status").Want(0, "power:   Active\napp:     stopped\nvolume:  \n", "")
	h.Beam("tv", "status").Want(0, "power:   Active\napp:     stopped\nvolume:  \n", "")
	tv.took(t, "GetTransportInfo", "GetVolume", "GetTransportInfo", "GetVolume")
	tv.set("PLAYING", "21") // (its volume null, as for one that doesn't say it)
	h.Beam("status", "--json").Want(0, strings.ReplaceAll(contract.Golden(t, "status-playing.json"), "HOST", tv.host), "")
	tv.set("STOPPED", "21")
	// What it says of the volume itself is the dlna tool's
	h.Beam("vol").WantMatch(1, "", `dlna: TV rejected GetVolume: .*UPnPError.*\n`)
	// And one whose player doesn't say its state is said to be in "?"
	tv.refuses("GetTransportInfo")
	h.Beam("status").Want(0, "power:   Active\napp:     ?\nvolume:  21\n", "")
	goDid(t, h, "beam status", "beam tv status", "beam status --json", "beam vol", "beam status")
}

// DLNA_PORT is checked first, by the dlna tool, whatever the command
func TestBadPort(t *testing.T) {
	t.Parallel()
	tv := newRenderer(t)
	h := newHome(t, tv.host).With("DLNA_PORT=x")
	for _, args := range [][]string{{"vol"}, {"vol", "7"}, {"vol", "up"}, {"mute"}, {"tv", "unmute"}} {
		h.Beam(args...).Want(1, "", "dlna: DLNA_PORT isn't a number: 'x'\n")
	}
	h.Beam("status").Want(0, "", "")
	h.Beam("tv", "status").Want(1, "", "")
	tv.took(t)
	goDid(t, h, "beam vol", "beam vol 7", "beam vol up", "beam mute", "beam tv unmute", "beam status", "beam tv status")
}

// A sleep timer: such a TV can't be turned off
func TestSleepTimer(t *testing.T) {
	t.Parallel()
	h := newHome(t, "127.0.0.9")
	refused := "beam: box is set up for casting only, so beam can't turn it off\n"
	h.Beam("tv", "off", "--in", "5m").Want(1, "", refused)
	h.Beam("off", "--in", "5m").Want(1, "", refused)
	h.Beam("tv", "off", "--cancel").Want(0, "box has no sleep timer\n", "")
	goDid(t, h, "beam tv off --in 5m", "beam off --in 5m", "beam tv off --cancel")
}
