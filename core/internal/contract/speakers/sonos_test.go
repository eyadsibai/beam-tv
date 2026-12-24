//go:build linux || darwin

package speakers

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// A Sonos linked in native TOML: beam vol, mute and unmute.

// anything is a pattern for any output.
const anything = `(?s).*`

// sonosUnreachable is what beam says when the Sonos at host can't be had, a pattern: why, in
// the parentheses, is the system's or the library's words.
func sonosUnreachable(host string) string {
	return `sonos: no answer from the Sonos at ` + regexp.QuoteMeta(host) + ` \(.+\)\n`
}

// refused is a refused connection to the Sonos, in Python's words, which beam keeps.
func refused() string {
	return fmt.Sprintf("sonos: no answer from the Sonos at 127.0.0.1 (<urlopen error [Errno %d] Connection refused>)\n",
		int(syscall.ECONNREFUSED))
}

func (h *home) sonosVolume() int { return h.sonos.State().Volume }

func TestSonos_BeamTVVolIsTheTVs(t *testing.T) {
	// beam vol is the Sonos's, beam tv vol the LG TV's own, whatever speaker is linked
	h := newHome(t)
	h.ok("", "vol", "30")
	if v, tv := h.sonosVolume(), tvState(h).Volume; v != 30 || tv != 12 {
		t.Errorf("the Sonos's volume %d and the TV's %d, want 30 and 12", v, tv)
	}
	set(t, h.sonos, to{"clear": true})
	for _, c := range []struct {
		args []string
		out  string
	}{{[]string{"tv", "vol"}, "volume:  12 \n"}, {[]string{"tv", "vol", "20"}, anything},
		{[]string{"living", "tv", "vol"}, "volume:  20 \n"}, {[]string{"tv", "mute"}, anything}} {
		if c.out == anything {
			h.Beam(c.args...).WantMatch(0, anything, "")
		} else {
			h.ok(c.out, c.args...)
		}
	}
	if s := tvState(h); s.Volume != 20 || !s.Muted {
		t.Errorf("the TV's volume %d (muted %v), want 20, muted", s.Volume, s.Muted)
	}
	h.Beam("tv", "unmute").WantMatch(0, anything, "")
	if tvState(h).Muted {
		t.Error("the TV is still muted")
	}
	want(t, "the Sonos's actions", actions(h.sonos), []string{})
}

func tvState(h *home) (s lg.State) {
	h.t.Helper()
	h.tv.State(&s)
	return s
}

func TestSonos_BeamTVByLGsOtherNames(t *testing.T) {
	// A TV kind alias in TOML goes straight to beam-core too.
	h := newHome(t)
	for _, kind := range []string{"lgtv", "webos", "LG"} {
		h.ConfigTOML("default = 'living'\n[tv.living]\nkind = '" + (kind) + "'\nhost = '" + (h.tvHost) + "'\n")
		h.ok("volume:  12 \n", "tv", "vol")
	}
}

func TestSonos_Vol(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{"vol"}, {"volume"}} {
		set(t, h.sonos, to{"clear": true})
		h.ok("25\n", args...)
		want(t, name(args), actions(h.sonos), []string{"GetVolume"})
	}
	h.tvUntouched()
}

func TestSonos_Set(t *testing.T) {
	h := newHome(t)
	for _, n := range []string{"30", "0", "100"} {
		set(t, h.sonos, to{"clear": true})
		h.ok("", "vol", n)
		want(t, "vol "+n, actions(h.sonos), []string{"SetVolume DesiredVolume=" + n})
		want(t, "vol "+n+": the volume", strconv.Itoa(h.sonosVolume()), n)
	}
	h.tvUntouched()
}

func TestSonos_SetPast100IsHeldTo100(t *testing.T) {
	h := newHome(t)
	h.ok("", "vol", "150")
	want(t, "actions", actions(h.sonos), []string{"SetVolume DesiredVolume=100"})
}

func TestSonos_AVolumeThatIsntANumber(t *testing.T) {
	h := newHome(t)
	// (.5 and 1.5e0 for a decimal: the seal reads 1.5 as the address 1.0.0.5, and runs nothing with
	// one past loopback. It's refused as no number: 150 is held to 100, not refused)
	for _, n := range []string{"-5", "abc", ".5", "1.5e0"} {
		h.fails("sonos: usage: volume [0-100]\n", "vol", n)
	}
	want(t, "actions", actions(h.sonos), []string{})
	h.tvUntouched()
}

func TestSonos_UpAndDown(t *testing.T) {
	h := newHome(t)
	h.ok("", "vol", "up")
	want(t, "the volume", h.sonosVolume(), 30)
	h.ok("", "vol", "down")
	h.ok("", "vol", "down")
	want(t, "actions", actions(h.sonos), []string{"SetRelativeVolume Adjustment=5", "SetRelativeVolume Adjustment=-5",
		"SetRelativeVolume Adjustment=-5"})
	want(t, "the volume", h.sonosVolume(), 20)
	h.tvUntouched()
}

func TestSonos_UpAndDownAtTheEnds(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"volume": 98})
	h.ok("", "vol", "up")
	want(t, "the volume", h.sonosVolume(), 100)
	set(t, h.sonos, to{"volume": 3})
	h.ok("", "vol", "down")
	want(t, "the volume", h.sonosVolume(), 0)
}

func TestSonos_MuteAndUnmute(t *testing.T) {
	h := newHome(t)
	h.ok("", "mute")
	want(t, "muted", h.sonos.State().Muted, true)
	h.ok("", "unmute")
	want(t, "muted", h.sonos.State().Muted, false)
	want(t, "actions", actions(h.sonos), []string{"SetMute DesiredMute=1", "SetMute DesiredMute=0"})
	h.tvUntouched()
}

func TestSonos_TheSpeakerRefuses(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"errors": to{"GetVolume": 501, "SetVolume": 402, "SetRelativeVolume": 701, "SetMute": 800}})
	h.fails("sonos: the speaker refused GetVolume (UPnP error 501)\n", "vol")
	h.fails("sonos: the speaker refused SetVolume (UPnP error 402)\n", "vol", "30")
	h.fails("sonos: the speaker refused SetRelativeVolume (UPnP error 701)\n", "vol", "up")
	h.fails("sonos: the speaker refused SetMute (UPnP error 800)\n", "mute")
	h.fails("sonos: the speaker refused SetMute (UPnP error 800)\n", "unmute")
	h.tvUntouched()
}

func TestSonos_AnHTTPErrorWithoutAUPnPFault(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"garbled": to{"GetVolume": "http503", "SetMute": "http503"}})
	h.fails("sonos: the speaker refused GetVolume (HTTP 503)\n", "vol")
	h.fails("sonos: the speaker refused SetMute (HTTP 503)\n", "mute")
}

func TestSonos_AReplyThatIsntSOAP(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"garbled": to{"GetVolume": "junk", "SetRelativeVolume": "junk"}})
	h.fails("sonos: the speaker's reply had no CurrentVolume\n", "vol")
	h.fails("sonos: the speaker's reply had no NewVolume\n", "vol", "up")
}

func TestSonos_AnOversizedReplyIsCutOff(t *testing.T) {
	// The answer comes after 128 KiB of padding; no more than 64 KiB of a reply is read
	h := newHome(t)
	set(t, h.sonos, to{"garbled": to{"GetVolume": "huge"}})
	h.fails("sonos: the speaker's reply had no CurrentVolume\n", "vol")
}

func TestSonos_AReplyThatIsntHTTP(t *testing.T) {
	// Python's words for it quote the line; what reaches the terminal is printable
	h := newHome(t)
	set(t, h.sonos, to{"garbled": to{"GetVolume": "badstatus"}})
	r := h.Beam("vol")
	r.WantMatch(1, "", sonosUnreachable(loopback))
	if strings.Contains(r.Err, "\x1b") {
		t.Errorf("an escape reached the terminal: %q", r.Err)
	}
}

func TestSonos_AStatusLineThatsNotAStatus(t *testing.T) {
	// http.client's BadStatusLine: the line itself
	h := newHome(t)
	set(t, h.sonos, to{"garbled": to{"GetVolume": "badversion"}})
	h.fails("sonos: no answer from the Sonos at 127.0.0.1 (HTTP/1.1 abc OK)\n", "vol")
}

func TestSonos_Silence(t *testing.T) {
	// the request was sent: http.client's words, which urllib doesn't wrap in "<urlopen error ...>"
	h := newHome(t)
	set(t, h.sonos, to{"silent": []string{"GetVolume"}})
	start := time.Now()
	h.fails("sonos: no answer from the Sonos at 127.0.0.1 (timed out)\n", "vol")
	if took := time.Since(start); took >= 30*time.Second {
		t.Errorf("it took %v", took)
	}
}

func TestSonos_HangingUp(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"garbled": to{"GetVolume": "hangup"}})
	h.fails("sonos: no answer from the Sonos at 127.0.0.1 (Remote end closed connection without response)\n", "vol")
}

func TestSonos_NothingAtTheAddress(t *testing.T) {
	h := newHome(t)
	off := h.with("BEAM_SONOS_PORT=" + strconv.Itoa(closedPort(t)))
	off.fails(refused(), "vol")
	off.fails(refused(), "mute")
	h.tvUntouched()
}

// beam status, with a Sonos.

func TestSonosStatus(t *testing.T) {
	newHome(t).ok(tvStatus+"sonos:   volume 25, PLAYING\n", "status")
}

func TestSonosStatus_MutedAndPaused(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"muted": true, "playback": "PAUSED_PLAYBACK"})
	h.ok(tvStatus+"sonos:   volume 25, muted, PAUSED_PLAYBACK\n", "status")
	set(t, h.sonos, to{"muted": false, "playback": "STOPPED"})
	h.ok(tvStatus+"sonos:   volume 25, STOPPED\n", "status")
}

func TestSonosStatus_AsksTheThreeParts(t *testing.T) {
	h := newHome(t)
	h.ok(tvStatus+"sonos:   volume 25, PLAYING\n", "status")
	got := actions(h.sonos)
	slices.Sort(got)
	want(t, "actions", got, []string{"GetMute", "GetTransportInfo", "GetVolume"})
}

func TestSonosStatus_APartThatFailsIsLeftOut(t *testing.T) {
	// (muted, each time: a mute that can't be asked isn't said)
	h := newHome(t)
	for _, c := range []struct {
		errors []string
		line   string
	}{{[]string{"GetTransportInfo"}, "volume 25, muted, ?"},
		{[]string{"GetVolume"}, "volume ?, muted, PLAYING"},
		{[]string{"GetMute"}, "volume 25, PLAYING"},
		{[]string{"GetVolume", "GetTransportInfo"}, "volume ?, muted, ?"},
		{[]string{"GetVolume", "GetMute", "GetTransportInfo"}, "volume ?, ?"}} {
		errors := to{}
		for _, a := range c.errors {
			errors[a] = 501
		}
		set(t, h.sonos, to{"errors": errors, "muted": true})
		h.ok(tvStatus+"sonos:   "+c.line+"\n", "status")
	}
}

func TestSonosStatus_Unreachable(t *testing.T) {
	h := newHome(t)
	h.with("BEAM_SONOS_PORT="+strconv.Itoa(closedPort(t))).ok(tvStatus+"sonos:   volume ?, ?\n", "status")
}

func TestSonosStatus_JSON(t *testing.T) {
	h := newHome(t)
	h.ok(jq(t, h.status(speaker("arc", "sonos", 25, false, "PLAYING"))), "status", "--json")
}

func TestSonosStatus_JSONMuted(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"muted": true, "playback": "PAUSED_PLAYBACK"})
	h.ok(jq(t, h.status(speaker("arc", "sonos", 25, true, "PAUSED_PLAYBACK"))), "status", "--json")
}

func TestSonosStatus_JSONWithAPartFailing(t *testing.T) {
	h := newHome(t)
	set(t, h.sonos, to{"errors": to{"GetTransportInfo": 501}})
	h.ok(jq(t, h.status(speaker("arc", "sonos", 25, false, ""))), "status", "--json")
	set(t, h.sonos, to{"errors": to{"GetVolume": 501}, "muted": true})
	h.ok(jq(t, h.status(speaker("arc", "sonos", -1, true, "PLAYING"))), "status", "--json")
}

func TestSonosStatus_JSONUnreachable(t *testing.T) {
	h := newHome(t)
	h.with("BEAM_SONOS_PORT="+strconv.Itoa(closedPort(t))).ok(jq(t, h.status(speaker("arc", "sonos", -1, false, ""))),
		"status", "--json")
}

// A Sonos at an IPv6 address with its interface (a link-local one needs it): here ::1%1,
// with the simulator behind it.
func TestSonos_OnAnInterface(t *testing.T) {
	h := newHome(t)
	hosts := relay(t, h.sonos.Port())
	h.configured(h.link, replaced(h.speakerLines(), speakerTable("arc", "sonos", loopback), speakerTable("arc", "sonos", "::1%1")))
	h.ok("", "vol", "30")
	h.ok("30\n", "vol")
	h.ok("30\n", "sonos", "volume")
	want(t, "the volume", h.sonosVolume(), 30)
	// the interface is this computer's, so it isn't sent (RFC 6874)
	want(t, "the Host headers", hosts(), []string{"[::1]:" + strconv.Itoa(h.sonos.Port())})
}

// relay passes each request to [::1]:port on to the Sonos simulator on 127.0.0.1, and its
// answer back: hosts is the Host headers it has seen, each once.
func relay(t *testing.T, port int) (hosts func() []string) {
	t.Helper()
	l, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	contract.Need(t, err == nil, fmt.Sprintf("no ::1 here: %v", err))
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	seen := []string{}
	host := regexp.MustCompile(`(?mi)^Host: (.*?)\r$`)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				out, err := net.DialTimeout("tcp", net.JoinHostPort(loopback, strconv.Itoa(port)), 5*time.Second)
				if err != nil {
					return
				}
				defer out.Close()
				var request []byte
				r := bufio.NewReader(c)
				for !strings.Contains(string(request), "</s:Envelope>") {
					b := make([]byte, 65536)
					n, err := r.Read(b)
					request = append(request, b[:n]...)
					if err != nil {
						return
					}
				}
				mu.Lock()
				for _, m := range host.FindAllStringSubmatch(string(request), -1) {
					if !slices.Contains(seen, m[1]) {
						seen = append(seen, m[1])
					}
				}
				mu.Unlock()
				out.Write(request)
				go func() { io.Copy(io.Discard, r); out.Close() }() // the client's done: so is this
				io.Copy(c, out)
			}()
		}
	}()
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// replaced is lines with old as new.
func replaced(lines []string, old, new string) []string {
	out := slices.Clone(lines)
	for i, l := range out {
		out[i] = strings.ReplaceAll(l, old, new)
	}
	return out
}

// Older machine-learned data remains supported by the native settings reader.
func newLinkedInLearnedFile(t *testing.T) *home {
	h := newLinked(t, "arc")
	h.configured("", h.speakerLines()[1:])
	h.File("state/beam/learned", "BEAM_TV_living='lg "+h.tvHost+" sonos=arc'\nBEAM_SONOS_arc="+loopback+"\n", 0o600)
	return h
}

func TestSonosLinkedInLearnedFile_VolAndMute(t *testing.T) {
	h := newLinkedInLearnedFile(t)
	h.ok("25\n", "vol")
	h.ok("", "vol", "40")
	h.ok("", "mute")
	if s := h.sonos.State(); s.Volume != 40 || !s.Muted {
		t.Errorf("the Sonos's volume %d (muted %v), want 40, muted", s.Volume, s.Muted)
	}
}

func TestSonosLinkedInLearnedFile_Status(t *testing.T) {
	h := newLinkedInLearnedFile(t)
	set(t, h.sonos, to{"volume": 40, "muted": true})
	h.ok(tvStatus+"sonos:   volume 40, muted, PLAYING\n", "status")
	h.ok(jq(t, h.status(speaker("arc", "sonos", 40, true, "PLAYING"))), "status", "--json")
}
