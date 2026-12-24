//go:build linux || darwin

package emulator

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const (
	lgPort   = 1817
	lgMAC    = "02:00:00:00:00:20"
	lgLive   = "com.webos.app.livetv"
	lgHomeID = "com.webos.app.home"
	lgName   = "[LG] webOS TV OLED55C1PVA"
	lgModel  = "OLED55C1PVA"
)

type lgFields = map[string]any

func lgState(t *testing.T) lgFields {
	t.Helper()
	return State(t, LG, lgPort)
}

func lgSet(t *testing.T, changes lgFields) {
	t.Helper()
	Set(t, LG, lgPort, changes)
}

func lgReset(t *testing.T) {
	t.Helper()
	lgSet(t, lgFields{
		"clear": true, "pairing": "accept", "power": "on", "keyboard": false,
		"text": "", "app": lgLive, "screenshot": []int{24, 32, 48}, "volume": 12, "muted": false,
		"sound_output": "tv_speaker", "stall_handshakes": 0,
	})
}

// These tests run sequentially against the same externally launched LG in the
// emulator network. Reset the TV's observations before each scenario.
func lgPrepare(t *testing.T) {
	t.Helper()
	Need(t, LG, 3001)
	t.Cleanup(func() { lgSet(t, lgFields{"pairing": "accept", "power": "on", "keyboard": false}) })
	lgReset(t)
}

func lgTVHome(t *testing.T, pair bool) *contract.Home {
	t.Helper()
	lgPrepare(t)
	h := NewHome(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nmac = '" + (lgMAC) + "'\nkind = 'lg'\nhost = '" + (LG) + "'\n")
	if pair {
		// The original suite shared a home and its saved pairing key. Pair each
		// independent home first, then reset the TV as the original setUp did.
		lgOK(t, lgTV(h, "status"))
		lgReset(t)
	}
	return h
}

func lgTV(h *contract.Home, args ...string) *contract.Result {
	return h.Beam(append([]string{"tv"}, args...)...)
}

func lgOK(t *testing.T, r *contract.Result) *contract.Result {
	t.Helper()
	if r.Code != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	return r
}

func lgFails(t *testing.T, r *contract.Result, message string) {
	t.Helper()
	if r.Code == 0 {
		t.Errorf("unexpected success: stdout %q, stderr %q", r.Out, r.Err)
	}
	lgContains(t, r.Err, message)
}

func lgContains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("%q does not contain %q", text, want)
	}
}

func lgEqual(t *testing.T, field string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", field, got, want)
	}
}

func lgObject(t *testing.T, value any) lgFields {
	t.Helper()
	obj, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected a JSON object, got %T", value)
	}
	return obj
}

func lgArray(t *testing.T, value any) []any {
	t.Helper()
	array, ok := value.([]any)
	if !ok {
		t.Fatalf("expected a JSON array, got %T", value)
	}
	return array
}

func lgJSON(t *testing.T, text string) lgFields {
	t.Helper()
	var obj lgFields
	if err := json.Unmarshal([]byte(text), &obj); err != nil || obj == nil {
		t.Fatalf("could not decode JSON object: %v", err)
	}
	return obj
}

func lgRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLG_SetupPairsOnceAndKeepsTheKeyPrivate(t *testing.T) {
	lgPrepare(t)
	h := NewHome(t)
	prompts, ok := lgState(t)["prompts"].(float64)
	if !ok {
		t.Fatal("the simulator did not report its pairing prompt count")
	}
	r := h.Beam("setup", LG)
	if r.Code != 0 {
		t.Fatalf("setup failed: exit %d", r.Code)
	}
	lgEqual(t, "pairing prompts", lgState(t)["prompts"], prompts+1)
	key := h.Path("config/beam/keys/lg.lg-client-key")
	st, err := os.Stat(key)
	if err != nil {
		t.Fatal(err)
	}
	lgEqual(t, "key permissions", st.Mode().Perm(), os.FileMode(0o600))
	secret := strings.TrimSpace(string(lgRead(t, key)))
	if secret == "" || strings.Contains(r.Out+r.Err, secret) {
		t.Fatal("the issued pairing key appeared in the setup output, or was empty")
	}
	lgContains(t, r.Out, "LG webOS: full control")
	if r := h.Beam("status"); r.Code != 0 {
		t.Fatalf("status with the saved key failed: exit %d", r.Code)
	}
	lgEqual(t, "pairing prompts after status", lgState(t)["prompts"], prompts+1)
}

func TestLG_RefusedPairingSaysSo(t *testing.T) {
	lgPrepare(t)
	h := NewHome(t)
	h.ConfigTOML("default = 'tv'\n[tv.tv]\nkind = 'lg'\nhost = '" + (LG) + "'\n")
	lgSet(t, lgFields{"pairing": "deny"})
	lgFails(t, lgTV(h, "status"), "pairing refused: 403 User denied access")
	if _, err := os.Stat(h.Path("config/beam/keys/tv.lg-client-key")); !os.IsNotExist(err) {
		t.Errorf("refused pairing left a key or the key could not be checked: %v", err)
	}
}

func TestLG_StatusVolumeAndMute(t *testing.T) {
	h := lgTVHome(t, true)
	lgOK(t, lgTV(h, "vol", "33"))
	lgOK(t, lgTV(h, "vol", "up"))
	lgEqual(t, "volume", lgState(t)["volume"], float64(34))
	lgOK(t, lgTV(h, "mute"))
	out := lgOK(t, lgTV(h, "status")).Out
	for _, want := range []string{"power:   Active", "app:     com.webos.app.livetv", "volume:  34 (muted)"} {
		lgContains(t, out, want)
	}
	lgOK(t, lgTV(h, "unmute"))
	lgEqual(t, "muted", lgState(t)["muted"], false)
	tv := lgObject(t, lgJSON(t, lgOK(t, h.Beam("status", "--json")).Out)["tv"])
	for k, want := range (lgFields{"backend": "lg", "reachable": true, "on": true, "volume": float64(34)}) {
		lgEqual(t, k, tv[k], want)
	}
}

func TestLG_AppsLaunchWithParamsAndClose(t *testing.T) {
	h := lgTVHome(t, true)
	lgContains(t, lgOK(t, lgTV(h, "apps")).Out, "youtube.leanback.v4")
	lgOK(t, lgTV(h, "app", "netflix"))
	lgEqual(t, "foreground", strings.TrimSpace(lgOK(t, lgTV(h, "foreground")).Out), "netflix")
	lgOK(t, lgTV(h, "app", "plex", "--params", `{"contentTarget": "x"}`))
	launches := lgArray(t, lgState(t)["launches"])
	if len(launches) == 0 {
		t.Fatal("the TV recorded no launches")
	}
	lgEqual(t, "last launch", launches[len(launches)-1], lgFields{"id": "cdp-30", "params": lgFields{"contentTarget": "x"}})
	lgContains(t, lgOK(t, lgTV(h, "close", "plex")).Out, "back to Netflix")
	lgEqual(t, "app", lgState(t)["app"], "netflix")
	lgOK(t, lgTV(h, "app", "plex"))
	lgOK(t, lgTV(h, "close", "--home", "plex"))
	lgEqual(t, "app", lgState(t)["app"], lgHomeID)
	lgFails(t, lgTV(h, "app", "com.example.nothere"), "app failed")
}

func TestLG_SystemAppsLaunchByIDButArentLaunchPoints(t *testing.T) {
	h := lgTVHome(t, true)
	apps := lgOK(t, lgTV(h, "apps")).Out
	for _, system := range []string{lgHomeID, lgLive, "com.webos.app.hdmi1"} {
		if strings.Contains(apps, system) {
			t.Errorf("system app %q was in the launch points", system)
		}
	}
	for _, name := range [][]string{{"app", "home"}, {"app", "hdmi", "1"}} {
		lgFails(t, lgTV(h, name...), "no app matching")
	}
	lgOK(t, lgTV(h, "app", "com.webos.app.hdmi1"))
	lgEqual(t, "app", lgState(t)["app"], "com.webos.app.hdmi1")
}

func TestLG_Inputs(t *testing.T) {
	h := lgTVHome(t, true)
	readInputs := func() map[string]string {
		t.Helper()
		result := map[string]string{}
		for _, line := range strings.Split(strings.TrimSuffix(lgOK(t, lgTV(h, "input")).Out, "\n"), "\n") {
			line = strings.TrimSpace(line)
			fields := strings.Fields(line)
			if len(fields) < 2 {
				t.Fatalf("unexpected input line %q", line)
			}
			result[fields[0]] = strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		}
		return result
	}
	listed := readInputs()
	lgContains(t, listed["HDMI_3"], "(nothing connected)")
	for _, id := range []string{"HDMI_1", "HDMI_2"} {
		if listed[id] == "" || strings.Contains(listed[id], "(nothing connected)") {
			t.Errorf("%s unexpectedly reported %q", id, listed[id])
		}
	}
	lgContains(t, listed["HDMI_1"], "Game Console")
	t.Cleanup(func() { lgSet(t, lgFields{"inputs": lgFields{"HDMI_1": lgFields{"hdmiPlugIn": true}}}) })
	lgSet(t, lgFields{"inputs": lgFields{"HDMI_1": lgFields{"hdmiPlugIn": false}}})
	lgContains(t, readInputs()["HDMI_1"], "(nothing connected)")
	lgSet(t, lgFields{"inputs": lgFields{"HDMI_1": lgFields{"hdmiPlugIn": true}}})
	lgContains(t, lgOK(t, lgTV(h, "input", "2")).Out, "switched to HDMI_2 (PC)")
	lgEqual(t, "app", lgState(t)["app"], "com.webos.app.hdmi2")
}

func TestLG_KeysGoThroughThePointerSocket(t *testing.T) {
	h := lgTVHome(t, true)
	lgOK(t, lgTV(h, "key", "home", "UP", "ENTER"))
	s := lgState(t)
	lgEqual(t, "keys", s["keys"], []any{"HOME", "UP", "ENTER"})
	lgEqual(t, "app", s["app"], lgHomeID)
}

func TestLG_TypingWarnsWhenTheKeyboardIsClosed(t *testing.T) {
	h := lgTVHome(t, true)
	lgContains(t, lgOK(t, lgTV(h, "type", "hello")).Err, "system keyboard isn't open")
	lgSet(t, lgFields{"keyboard": true})
	lgEqual(t, "stderr", lgOK(t, lgTV(h, "type", "--enter", " world")).Err, "")
	s := lgState(t)
	lgEqual(t, "text", s["text"], "hello world")
	if !slices.Contains(lgArray(t, s["keys"]), "ENTER") {
		t.Error("typing with --enter did not press ENTER")
	}
}

func TestLG_ToastMediaAndScreen(t *testing.T) {
	h := lgTVHome(t, true)
	lgOK(t, lgTV(h, "notify", "dinner", "is", "ready"))
	lgOK(t, lgTV(h, "pause"))
	lgOK(t, lgTV(h, "ff"))
	lgOK(t, lgTV(h, "screen", "off"))
	s := lgState(t)
	lgEqual(t, "toasts", s["toasts"], []any{"dinner is ready"})
	lgEqual(t, "media", s["media"], []any{"pause", "fastForward"})
	lgEqual(t, "power", s["power"], "Screen Off")
	lgOK(t, lgTV(h, "screen", "on"))
	lgEqual(t, "power", lgState(t)["power"], "Active")
}

func TestLG_OffThenWakeOnLAN(t *testing.T) {
	h := lgTVHome(t, true)
	lgOK(t, lgTV(h, "off"))
	Wait(t, "the TV to turn off", func() bool { return lgState(t)["power"] == "off" })
	lgFails(t, lgTV(h, "status"), "not reachable")
	// The real Beam command must send its magic packet inside the synthetic
	// network, and the simulator's actual Wake-on-LAN receiver must wake it.
	lgContains(t, lgOK(t, h.Beam("tv", "on")).Out, "wake packet sent")
	Wait(t, "Wake-on-LAN to wake it", func() bool { return lgState(t)["power"] == "Active" })
	Wait(t, "beam wait-tv", func() bool { return h.Beam("wait-tv", "10").Code == 0 })
	lgOK(t, lgTV(h, "status"))
}

func lgPNG(t *testing.T, data []byte) (image.Point, [3]uint8) {
	t.Helper()
	// Retain the original 8-bit RGB/RGBA PNG header assertion as well as
	// decoding the actual top-left pixel and dimensions.
	if len(data) < 33 || !bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")) ||
		string(data[12:16]) != "IHDR" || data[24] != 8 || (data[25] != 2 && data[25] != 6) {
		t.Fatal("screenshot is not an 8-bit RGB/RGBA PNG")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	c := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	return img.Bounds().Size(), [3]uint8{c.R, c.G, c.B}
}

func TestLG_ShotSavesTheScreen(t *testing.T) {
	h := lgTVHome(t, true)
	lgSet(t, lgFields{"screenshot": []int{200, 30, 30}})
	out := h.Path("tv.png")
	r := lgOK(t, lgTV(h, "shot", out))
	lgEqual(t, "stdout", strings.TrimSpace(r.Out), out)
	lgEqual(t, "stderr", r.Err, "")
	size, rgb := lgPNG(t, lgRead(t, out))
	lgEqual(t, "dimensions", size, image.Pt(960, 540))
	for i, want := range []int{200, 30, 30} {
		if delta := int(rgb[i]) - want; delta < -2 || delta > 2 {
			t.Errorf("pixel %v is outside tolerance of RGB (200, 30, 30)", rgb)
		}
	}
	s := lgState(t)
	lgEqual(t, "shots", s["shots"], float64(1))
	lgEqual(t, "fetches", s["fetches"], float64(1))
	lgSet(t, lgFields{"screenshot": []int{0, 0, 0}})
	lgContains(t, lgOK(t, lgTV(h, "shot", out)).Err, "the screenshot is black")
	_, rgb = lgPNG(t, lgRead(t, out))
	lgEqual(t, "black pixel", rgb, [3]uint8{0, 0, 0})

	frame := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.NRGBA{R: 1, G: 2, B: 3, A: 255}), image.Point{}, draw.Src)
	var body bytes.Buffer
	if err := png.Encode(&body, frame); err != nil {
		t.Fatal(err)
	}
	lgSet(t, lgFields{"screenshot": base64.StdEncoding.EncodeToString(body.Bytes())})
	lgOK(t, lgTV(h, "shot", out))
	size, rgb = lgPNG(t, lgRead(t, out))
	lgEqual(t, "custom dimensions", size, image.Pt(4, 2))
	lgEqual(t, "custom pixel", rgb, [3]uint8{1, 2, 3})
	code, _, _ := Request(t, LG, lgPort, "POST", "/_sim/set", []byte(`{"screenshot":"not an image"}`))
	lgEqual(t, "invalid screenshot HTTP status", code, http.StatusBadRequest)
}

func TestLG_SettingsTheSimCantTakeGetA400(t *testing.T) {
	lgPrepare(t)
	for _, body := range []string{
		"[]", `"on"`, `{"inputs": true}`, `{"inputs": {"HDMI_1": true}}`,
		`{"stall_handshakes": 1e309}`, `{"screenshot": [1e309, 0, 0]}`,
	} {
		t.Run(body, func(t *testing.T) {
			code, _, _ := Request(t, LG, lgPort, "POST", "/_sim/set", []byte(body))
			lgEqual(t, "HTTP status", code, http.StatusBadRequest)
		})
	}
}

// lgSSAP is the bare WebSocket client of the original emulator test, independent
// of the Beam driver. It requests real firmware-style read-only calls and captures
// over the plain simulator port, using masked client JSON frames.
type lgSSAP struct {
	t    *testing.T
	conn net.Conn
	in   *bufio.Reader
	n    int
}

func newLGSSAP(t *testing.T) *lgSSAP {
	t.Helper()
	conn := Dial(t, LG, 3000)
	t.Cleanup(func() { conn.Close() })
	s := &lgSSAP{t: t, conn: conn, in: bufio.NewReader(conn)}
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf("GET / HTTP/1.1\r\nHost: %s:3000\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		LG, base64.StdEncoding.EncodeToString(key))
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	// Read the actual HTTP upgrade and retain any buffered bytes for frames.
	status, err := s.in.ReadSlice('\n')
	if err != nil || !bytes.HasPrefix(status, []byte("HTTP/1.1 101 ")) {
		t.Fatalf("SSAP upgrade returned %q: %v", status, err)
	}
	total := len(status)
	for {
		line, err := s.in.ReadSlice('\n')
		if err != nil {
			t.Fatal(err)
		}
		total += len(line)
		if total > 64<<10 {
			t.Fatal("SSAP upgrade headers exceeded the test read limit")
		}
		if bytes.Equal(line, []byte("\r\n")) {
			break
		}
	}
	s.send(lgFields{"type": "register", "id": "reg", "payload": lgFields{"pairingType": "PROMPT"}})
	for s.recv()["type"] != "registered" {
	}
	return s
}

func (s *lgSSAP) send(msg lgFields) {
	s.t.Helper()
	if err := s.conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		s.t.Fatal(err)
	}
	data, err := json.Marshal(msg)
	if err != nil {
		s.t.Fatal(err)
	}
	var frame []byte
	switch {
	case len(data) < 126:
		frame = []byte{0x81, 0x80 | byte(len(data))}
	case len(data) <= 65535:
		frame = binary.BigEndian.AppendUint16([]byte{0x81, 0x80 | 126}, uint16(len(data)))
	default:
		s.t.Fatal("test SSAP request is too large")
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		s.t.Fatal(err)
	}
	frame = append(frame, mask...)
	for i, b := range data {
		frame = append(frame, b^mask[i%len(mask)])
	}
	if _, err := s.conn.Write(frame); err != nil {
		s.t.Fatal(err)
	}
}

func (s *lgSSAP) read(n int) []byte {
	s.t.Helper()
	b := make([]byte, n)
	if _, err := io.ReadFull(s.in, b); err != nil {
		s.t.Fatal(err)
	}
	return b
}

func (s *lgSSAP) recv() lgFields {
	s.t.Helper()
	for {
		head := s.read(2)
		if head[1]&0x80 != 0 {
			s.t.Fatal("server sent a masked SSAP frame")
		}
		size := uint64(head[1] & 0x7f)
		switch size {
		case 126:
			size = uint64(binary.BigEndian.Uint16(s.read(2)))
		case 127:
			size = binary.BigEndian.Uint64(s.read(8))
		}
		if size > 4<<20 {
			s.t.Fatal("SSAP frame exceeded the test's read limit")
		}
		content := s.read(int(size))
		if head[0]&0x0f == 1 {
			return lgJSON(s.t, string(content))
		}
	}
}

func (s *lgSSAP) request(uri string) lgFields {
	s.t.Helper()
	s.n++
	id := fmt.Sprintf("req%d", s.n)
	s.send(lgFields{"type": "request", "id": id, "uri": uri})
	for {
		msg := s.recv()
		if msg["id"] == id {
			return msg
		}
	}
}

func (s *lgSSAP) close() {
	s.conn.Close()
}

func lgShotURI(t *testing.T) string {
	t.Helper()
	tv := newLGSSAP(t)
	defer tv.close()
	uri, ok := lgObject(t, tv.request("ssap://tv/executeOneShot")["payload"])["imageUri"].(string)
	if !ok {
		t.Fatal("the TV gave no screenshot URI")
	}
	return uri
}

func lgImage(t *testing.T, raw string) []byte {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() != LG || u.Port() != "3000" || u.User != nil {
		t.Fatal("the screenshot URI did not name the emulator's SSAP HTTP port")
	}
	code, _, data := Request(t, LG, 3000, "GET", u.RequestURI(), nil)
	if code != http.StatusOK {
		t.Fatalf("screenshot fetch: HTTP %d", code)
	}
	return data
}

func TestLG_AScreenshotKeepsTheScreenItCaptured(t *testing.T) {
	lgPrepare(t)
	lgSet(t, lgFields{"screenshot": []int{255, 0, 0}})
	uri := lgShotURI(t)
	lgSet(t, lgFields{"screenshot": []int{0, 0, 255}})
	red := lgImage(t, uri)
	lgSet(t, lgFields{"screenshot": []int{255, 0, 0}})
	again := lgImage(t, lgShotURI(t))
	if !bytes.Equal(red, again) {
		t.Error("the older screenshot changed after the TV's screen changed")
	}
}

func TestLG_GridTypingReadsTheScreenshot(t *testing.T) {
	h := lgTVHome(t, true)
	lgSet(t, lgFields{"app": "cdp-30"})
	lgFails(t, lgTV(h, "gridtype", "abc"), "open Plex's search first")
	s := lgState(t)
	fetches, ok := s["fetches"].(float64)
	if !ok || fetches < 1 {
		t.Errorf("screenshot fetches = %v, want at least one", s["fetches"])
	}
	lgEqual(t, "fetches and shots", s["fetches"], s["shots"])
	lgEqual(t, "keys", s["keys"], []any{})
}

func TestLG_ADroppedHandshakeCostsTheStaggerNotATimeout(t *testing.T) {
	h := lgTVHome(t, false)
	lgSet(t, lgFields{"stall_handshakes": 1})
	start := time.Now()
	r := lgOK(t, lgTV(h.With("LGTV_DEBUG=1"), "status"))
	took := time.Since(start)
	lgContains(t, r.Out, "power:   Active")
	lgContains(t, r.Err, "attempt 2 of 2 won")
	if took >= 4500*time.Millisecond {
		t.Errorf("handshake retry took %v, want less than 4.5s", took)
	}
	s := lgState(t)
	lgEqual(t, "stalled", s["stalled"], float64(1))
	lgEqual(t, "stall_handshakes", s["stall_handshakes"], float64(0))
}

func TestLG_TheRealTVsReadOnlyCalls(t *testing.T) {
	h := lgTVHome(t, true)
	tv := newLGSSAP(t)
	defer tv.close()
	ok := func(uri string) lgFields {
		t.Helper()
		msg := tv.request(uri)
		lgEqual(t, "reply type", msg["type"], "response")
		payload := lgObject(t, msg["payload"])
		lgEqual(t, "returnValue", payload["returnValue"], true)
		return payload
	}
	lgOK(t, lgTV(h, "vol", "20"))
	lgOK(t, lgTV(h, "mute"))
	st := ok("ssap://audio/getStatus")
	lgEqual(t, "status volume", st["volume"], float64(20))
	lgEqual(t, "status mute", st["mute"], true)
	v := lgObject(t, st["volumeStatus"])
	lgEqual(t, "volumeStatus volume", v["volume"], float64(20))
	lgEqual(t, "volumeStatus mute", v["muteStatus"], true)
	lgOK(t, lgTV(h, "unmute"))
	const soundURI = "ssap://com.webos.service.apiadapter/audio/getSoundOutput"
	lgEqual(t, "soundOutput", ok(soundURI)["soundOutput"], "tv_speaker")
	lgSet(t, lgFields{"sound_output": "external_arc"})
	lgEqual(t, "soundOutput", ok(soundURI)["soundOutput"], "external_arc")
	lgEqual(t, "volume soundOutput", lgObject(t, ok("ssap://audio/getVolume")["volumeStatus"])["soundOutput"], "external_arc")
	info := ok("ssap://system/getSystemInfo")
	lgEqual(t, "modelName", info["modelName"], lgModel)
	wantKeys := []string{"features", "modelName", "programMode", "receiverType", "returnValue", "serialNumber"}
	lgEqual(t, "system info fields", slices.Sorted(maps.Keys(info)), wantKeys)
	services := lgArray(t, ok("ssap://api/getServiceList")["services"])
	lgEqual(t, "services count", len(services), 15)
	if !slices.ContainsFunc(services, func(v any) bool {
		return reflect.DeepEqual(v, lgFields{"name": "system.launcher", "version": float64(1)})
	}) {
		t.Error("the service list did not contain system.launcher version 1")
	}
	apps := map[string]lgFields{}
	for _, v := range lgArray(t, ok("ssap://com.webos.applicationManager/listApps")["apps"]) {
		app := lgObject(t, v)
		id, ok := app["id"].(string)
		if !ok {
			t.Fatal("app has no string id")
		}
		apps[id] = app
	}
	lgEqual(t, "home visible", apps[lgHomeID]["visible"], false)
	lgEqual(t, "netflix visible", apps["netflix"]["visible"], true)
	lps := ok("ssap://com.webos.applicationManager/listLaunchPoints")
	lgEqual(t, "caseDetail", lps["caseDetail"], lgFields{"change": []any{}})
	var netflix lgFields
	for _, v := range lgArray(t, lps["launchPoints"]) {
		app := lgObject(t, v)
		if app["id"] == "netflix" {
			netflix = app
			break
		}
	}
	if netflix == nil {
		t.Fatal("netflix was absent from launch points")
	}
	for _, field := range []string{"systemApp", "relaunch", "unmovable", "icon", "largeIcon", "bgColor", "lptype", "params", "bgImages", "installTime", "tileSize"} {
		if _, ok := netflix[field]; !ok {
			t.Errorf("netflix launch point omitted %q", field)
		}
	}
	sw := tv.request("ssap://com.webos.service.update/getCurrentSWInformation")
	lgEqual(t, "software information reply type", sw["type"], "error")
	lgEqual(t, "software information refusal", sw["error"], "401 insufficient permissions")
	lgEqual(t, "software information payload", sw["payload"], lgFields{})
	msg := tv.request("ssap://com.example/nothing")
	why, _ := msg["error"].(string)
	lgContains(t, why, "404")
}

type lgPipeOutput interface {
	Out() string
	Err() string
	Ended() bool
}

// lgPipe reads complete stdout lines in their original order. Partial writes
// are left unread until the final newline arrives.
type lgPipe struct {
	t    *testing.T
	p    lgPipeOutput
	seen int
}

func (p *lgPipe) scan(pred func(lgFields) bool) bool {
	text := p.p.Out()[p.seen:]
	for {
		line, rest, ok := strings.Cut(text, "\n")
		if !ok {
			return false
		}
		p.seen += len(line) + 1
		text = rest
		if pred(lgJSON(p.t, line)) {
			return true
		}
	}
}

func (p *lgPipe) until(what string, pred func(lgFields) bool) {
	p.t.Helper()
	Wait(p.t, what, func() bool {
		if p.scan(pred) {
			return true
		}
		if p.p.Ended() {
			// Ended guarantees the final output has arrived, even if it was
			// written after our previous snapshot.
			if p.scan(pred) {
				return true
			}
			p.t.Fatalf("pipe ended before %s: stdout %q, stderr %q", what, p.p.Out(), p.p.Err())
		}
		return false
	})
}

// A process can finish collecting stdout after the poll's snapshot but before
// its completion check. This fixture makes that exact ordering deterministic.
type lgFinishingPipe struct {
	out, final string
}

func (p *lgFinishingPipe) Out() string { return p.out }
func (p *lgFinishingPipe) Err() string { return "" }
func (p *lgFinishingPipe) Ended() bool {
	p.out = p.final
	return true
}

func TestLGPipeReadsLastCompleteLineWhenProcessEnds(t *testing.T) {
	const first = "{\"ready\":true}\n"
	const last = "{\"power\":\"Active Standby\"}\n"
	stream := &lgFinishingPipe{out: first + last[:len(last)-1], final: first + last}
	p := lgPipe{t: t, p: stream}
	var events []lgFields
	p.until("Active Standby event", func(m lgFields) bool {
		events = append(events, m)
		return m["power"] == "Active Standby"
	})
	lgEqual(t, "events in order", events, []lgFields{{"ready": true}, {"power": "Active Standby"}})
	lgEqual(t, "read offset", p.seen, len(first+last))
}

func TestLG_TurningOffSaysSoToSubscribers(t *testing.T) {
	h := lgTVHome(t, true)
	process := h.Start("tv", "pipe")
	p := lgPipe{t: t, p: process}
	p.until("pipe ready", func(m lgFields) bool { return m["ready"] == true })
	lgOK(t, lgTV(h, "off"))
	p.until("Active Standby event", func(m lgFields) bool { return m["power"] == "Active Standby" })
	// The pipe can exit on its own after the standby event. Ending stdin
	// and reaping it works in either ordering, without racing a group kill.
	process.CloseInput()
	Wait(t, "pipe to stop after standby", process.Ended)
	process.Wait()
	lgSet(t, lgFields{"power": "on"})
	Wait(t, "the TV to come back", func() bool { return lgState(t)["power"] == "Active" })
}

func TestLG_DescriptionIsXMLWhateverTheName(t *testing.T) {
	h := lgTVHome(t, true)
	const name = "Tom & Jerry's <Den> TV"
	const model = "OLED<55>&C1"
	t.Cleanup(func() { lgSet(t, lgFields{"name": lgName, "model": lgModel}) })
	lgSet(t, lgFields{"name": name, "model": model})
	code, _, body := Request(t, LG, lgPort, "GET", "/description.xml", nil)
	lgEqual(t, "description HTTP status", code, http.StatusOK)
	var description struct {
		XMLName xml.Name `xml:"urn:schemas-upnp-org:device-1-0 root"`
		Device  struct {
			Name  string `xml:"urn:schemas-upnp-org:device-1-0 friendlyName"`
			Model string `xml:"urn:schemas-upnp-org:device-1-0 modelName"`
		} `xml:"urn:schemas-upnp-org:device-1-0 device"`
	}
	if err := xml.Unmarshal(body, &description); err != nil {
		t.Fatal(err)
	}
	lgEqual(t, "description friendlyName", description.Device.Name, name)
	lgEqual(t, "description modelName", description.Device.Model, model)
	var found []struct {
		Name string
		IP   string
	}
	if err := json.Unmarshal([]byte(lgOK(t, h.Beam("discover", "--json")).Out), &found); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(found, func(d struct {
		Name string
		IP   string
	}) bool {
		return d.IP == LG && d.Name == name
	}) {
		t.Errorf("discovery did not find the changed LG name on its emulator address: %+v", found)
	}
}

func TestLG_PipeFollowsTheTVAndSendsInput(t *testing.T) {
	h := lgTVHome(t, true)
	process := h.Start("tv", "pipe")
	p := lgPipe{t: t, p: process}
	p.until("pipe ready", func(m lgFields) bool { return m["ready"] == true })
	p.until("Live TV", func(m lgFields) bool { return m["app"] == lgLive })
	lgSet(t, lgFields{"app": "youtube.leanback.v4"})
	p.until("YouTube foreground", func(m lgFields) bool { return m["app"] == "youtube.leanback.v4" })
	lgSet(t, lgFields{"keyboard": true})
	p.until("keyboard open", func(m lgFields) bool { return m["keyboard"] == true })

	// Pointer and SSAP commands travel on separate connections. Wait for each
	// original group before sending the next.
	process.Write("key down\nmove 5 -3\nclick\nscroll 2\n")
	Wait(t, "the pointer commands to arrive", func() bool {
		s := lgState(t)
		return slices.Contains(lgArray(t, s["keys"]), "DOWN") && len(lgArray(t, s["pointer"])) == 3
	})
	process.Write("text abc\ndel 1\nenter\n")
	Wait(t, "the typing to arrive", func() bool { return slices.Contains(lgArray(t, lgState(t)["keys"]), "ENTER") })
	s := lgState(t)
	lgEqual(t, "keys", s["keys"], []any{"DOWN", "ENTER"})
	pointer := lgArray(t, s["pointer"])
	var types []any
	for _, event := range pointer {
		types = append(types, lgObject(t, event)["type"])
	}
	lgEqual(t, "pointer types", types, []any{"move", "click", "scroll"})
	if len(pointer) == 0 {
		t.Fatal("the TV received no pointer events")
	}
	first := lgObject(t, pointer[0])
	lgEqual(t, "pointer dx", first["dx"], "5")
	lgEqual(t, "pointer dy", first["dy"], "-3")
	lgEqual(t, "text", s["text"], "ab")

	process.CloseInput()
	Wait(t, "pipe to stop after stdin ends", process.Ended)
	process.Wait()
}
