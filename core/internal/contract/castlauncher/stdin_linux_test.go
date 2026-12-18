package castlauncher

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// Keep the client waiting for acknowledgement while checking the live command lines.
func TestBeamCastReadsTheLinkWithoutPuttingItInArguments(t *testing.T) {
	h := contract.New(t).With("DLNA_PORT=0")
	h.Config("BEAM_TV=viewer", `BEAM_TV_viewer="dlna 127.0.0.1"`)
	sh, err := exec.LookPath("sh")
	must(t, err)
	_, body, ok := strings.Cut(read(t, contract.Repo(".local/bin/cast")), "\n")
	if !ok {
		t.Fatal("the caster has no shell body")
	}
	h.File("install/bin/cast", "#!"+sh+"\n"+body, 0o755)
	must(t, os.Symlink("../install/bin/cast", h.Path("bin/cast")))
	// Use a separate runtime directory to learn the real caster's install identity.
	// The daemon may leave its old socket path after quit.
	probeDir := h.Path("probe")
	must(t, os.Mkdir(probeDir, 0o700))
	probe := h.With("XDG_RUNTIME_DIR=" + probeDir)
	probe.Run("cast", "pause").Want(0, "", "")
	hello := activeCasterIdentity(t, h.Path("probe/cast/control.sock"))
	probe.Run("cast", "quit").Want(0, "", "")

	must(t, os.Mkdir(h.Path("run/cast"), 0o700))
	socket := h.Path("run/cast/control.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	must(t, err)
	t.Cleanup(func() { listener.Close() })
	must(t, listener.SetDeadline(time.Now().Add(15*time.Second)))
	const sentinel = "test-caster-link-token"
	const link = "http://127.0.0.1:9/watch?token=" + sentinel
	p := h.Start("cast", "--stdin")
	p.Write(link + "\n")
	p.CloseInput()

	for {
		conn, err := listener.AcceptUnix()
		must(t, err)
		handled := func() bool {
			defer conn.Close()
			must(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
			var req struct {
				Cmd  string
				Args []string
			}
			if err := json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&req); err != nil {
				if errors.Is(err, io.EOF) { // a connection the client only checked
					return false
				}
				must(t, err)
			}
			if req.Cmd == "hello" {
				must(t, json.NewEncoder(conn).Encode(hello))
				return false
			}
			if req.Cmd != "play" || !slices.Equal(req.Args, []string{link}) {
				t.Fatalf("the live client sent %q with %d arguments, want play with the stdin link", req.Cmd, len(req.Args))
			}
			wantLinkOutsideArguments(t, p.PID(), sentinel)
			_, err := io.WriteString(conn, "{\"ok\":true}\n")
			must(t, err)
			return true
		}()
		if handled {
			break
		}
	}
	p.Wait().Want(0, "", "")
}

// Reuse the real fixture daemon's identity so a normal play keeps the fake at this socket.
func activeCasterIdentity(t *testing.T, socket string) json.RawMessage {
	t.Helper()
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = io.WriteString(conn, "{\"cmd\":\"hello\"}\n")
	must(t, err)
	var hello json.RawMessage
	must(t, json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&hello))
	return hello
}

// The beam process leads its own group, including the launcher and caster client.
func wantLinkOutsideArguments(t *testing.T, beamPID int, sentinel string) {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	must(t, err)
	seen := 0
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		group, err := syscall.Getpgid(pid)
		if err != nil || group != beamPID {
			continue
		}
		argv, err := os.ReadFile("/proc/" + entry.Name() + "/cmdline")
		if errors.Is(err, os.ErrNotExist) {
			continue // a helper in the group can exit while we scan
		}
		must(t, err)
		if len(argv) > 0 {
			seen++
		}
		if bytes.Contains(argv, []byte(sentinel)) {
			t.Errorf("a beam cast command line contains the fixture link token (PID %d)", pid)
		}
	}
	if seen == 0 {
		t.Fatal("the beam cast process group has no live command lines")
	}
}
