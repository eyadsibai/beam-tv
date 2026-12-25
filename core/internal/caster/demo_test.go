package caster

import (
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

func TestDemoUsesOnlyOfflineDirectMedia(t *testing.T) {
	if os.Getenv("BEAM_CASTER_DEMO_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoUsesOnlyOfflineDirectMedia$")
		cmd.Env = append(os.Environ(), "BEAM_CASTER_DEMO_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0700); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(media, "sample.mp4")
	if err := os.WriteFile(staged, []byte("clip"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := demomode.NewProfilePolicy(demomode.Endpoints{
		LGSSAP: netip.MustParseAddrPort("127.0.0.1:3000"), LGTLS: netip.MustParseAddrPort("127.0.0.1:3001"),
		LGDIAL: netip.MustParseAddrPort("127.0.0.1:36866"), LGControl: netip.MustParseAddrPort("127.0.0.1:1817"), Speaker: netip.MustParseAddrPort("127.0.0.1:1400"),
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err != nil {
		t.Fatal(err)
	}
	_, ran := tools(t, map[string]string{
		"ffprobe": `echo '{"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"20"},"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p","width":320,"height":180},{"codec_type":"audio","codec_name":"aac"}]}'`,
		"yt-dlp":  `echo "unexpected extractor"`, "ffmpeg": `echo "unexpected converter"`,
	})
	info, err := Probe(t.Context(), staged)
	if err != nil || info.Duration != 20 || len(info.Streams) != 2 || info.Streams[0].Width != 320 {
		t.Fatalf("offline sample: %v %v", info, err)
	}
	if got := ran(); len(got) != 1 || got[0] != "" {
		t.Fatalf("a program ran to read the embedded sample: %v", got)
	}
	if _, err := run(t.Context(), time.Second, "", "ffprobe", "-show_format", staged); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("probe accepted %v", err)
	}
	if _, err := Probe(t.Context(), filepath.Join(root, "not-staged.mp4")); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("unapproved probe: %v", err)
	}
	if _, err := run(t.Context(), time.Second, "", "yt-dlp", "--version"); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("extractor accepted: %v", err)
	}
	if _, err := run(t.Context(), time.Second, "", "ffmpeg", "--version"); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("converter accepted: %v", err)
	}
	if _, err := (&Conversion{Inputs: []string{staged}}).run(t.Context(), nil, io.Discard, 0, func(string, string) {}); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("stream converter accepted: %v", err)
	}
	if got := ran(); len(got) != 1 || got[0] != "" {
		t.Errorf("unsafe external tool was started: %v", got)
	}
	prep := &preparer{}
	if v, err := prep.file(t.Context(), item{Src: staged, Kind: "file", Transcode: true}, Target{}, false, 0, media, func() *Encoder { t.Error("demo tried a hardware encoder"); return nil }, func(string) {}); err == nil || v != nil {
		t.Error("demo prepared a conversion")
	}
	if _, err := prep.lookUp(t.Context(), "https://example.invalid/media"); !errors.Is(err, demomode.ErrOutside) {
		t.Error("demo allowed URL lookup")
	}
	if _, err := prep.prepareFor(t.Context(), item{Kind: "url"}, nil, Target{}, 0, false, func(string) {}); !errors.Is(err, demomode.ErrOutside) {
		t.Error("demo allowed remote preparation")
	}
	server := &Server{Port: 0}
	defer server.ForgetRelays()
	if _, err := server.Relay(nil, nil); !errors.Is(err, demomode.ErrOutside) {
		t.Error("demo allowed relay listener")
	}
	if _, done, err := server.Open("127.0.0.1", []string{"127.0.0.2"}); !errors.Is(err, demomode.ErrOutside) {
		if done != nil {
			done()
		}
		t.Error("demo caster admitted an unowned target")
	}
	base, done, err := server.Open("127.0.0.1", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("open demo media: %v", err)
	}
	u, _ := url.Parse(base + "/clip.mp4")
	if !p.AllowsMedia(u) {
		t.Error("caster served media before registering its listener")
	}
	done()
	if p.AllowsMedia(u) {
		t.Error("caster media remained authorized after closing")
	}
	if got := ran(); len(got) != 1 || got[0] != "" {
		t.Errorf("unexpected tools while preparing: %v", got)
	}
}

func TestDemoCasterPinsHostAndWillNotStartAService(t *testing.T) {
	if os.Getenv("BEAM_DEMO_CASTER_CLIENT_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoCasterPinsHostAndWillNotStartAService$")
		cmd.Env = append(os.Environ(), "BEAM_DEMO_CASTER_CLIENT_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo caster child: %v\n%s", err, out)
		}
		return
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "media"), 0700); err != nil {
		t.Fatal(err)
	}
	policy, err := demomode.NewProfilePolicy(demomode.Endpoints{
		LGSSAP: netip.MustParseAddrPort("127.0.0.1:3000"), LGTLS: netip.MustParseAddrPort("127.0.0.1:3001"), LGDIAL: netip.MustParseAddrPort("127.0.0.1:36866"), LGControl: netip.MustParseAddrPort("127.0.0.1:1817"), Speaker: netip.MustParseAddrPort("127.0.0.1:1400"),
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(policy); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAST_HOST", "127.0.0.2")
	if host, err := tvHost(t.Context(), "demo_tv"); err != nil || host != "127.0.0.1" {
		t.Errorf("demo used an unowned target: %q %v", host, err)
	}
	c := newClient(filepath.Join(root, "runtime", "cast"), filepath.Join(root, "state", "cast"), io.Discard)
	c.start = func(*os.File) *exec.Cmd {
		t.Error("demo attempted to start a detached caster")
		return exec.Command(filepath.Join(root, "no-such-executable"))
	}
	if _, _, err := c.reach("play", true); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("demo accepted an absent caster: %v", err)
	}
	foreign := filepath.Join(root, "foreign")
	if err := os.Mkdir(foreign, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, filepath.Join(root, "runtime")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "runtime"))
	svc := newService(c.dir, 0, &serviceLog{w: io.Discard})
	svc.unlock = func() {}
	defer func() {
		svc.unlock()
		if svc.listener != nil {
			svc.listener.Close()
		}
	}()
	if ok, _ := svc.reachable(false); ok {
		t.Error("demo recreated a caster through a substituted runtime path")
	}
	if _, err := os.Lstat(filepath.Join(foreign, "cast")); !os.IsNotExist(err) {
		t.Error("demo touched the foreign runtime directory")
	}
}
