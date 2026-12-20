//go:build linux || darwin

package real

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// mpvFramesFile, in the scratch home, has a line for each picture beam peek
// gave the mpv stand-in.
const mpvFramesFile = "mpv-stand-in-frames"

// isMPVStandIn is this executable run as the scratch's mpv, a link to it
// that only the peek journey's opt-in installs.
func isMPVStandIn(args []string) bool { return len(args) > 0 && filepath.Base(args[0]) == "mpv" }

// mpvStandIn is what beam peek finds as mpv in the scratch: it listens on
// the control socket beam names, notes each picture beam gives it and
// shows nothing. It ends when beam's connection does, when beam stops it,
// or after five minutes.
func mpvStandIn(args []string, get Lookup) int {
	sock := ""
	for _, arg := range args[1:] {
		if value, ok := strings.CutPrefix(arg, "--input-ipc-server="); ok {
			sock = value
		}
	}
	home := get("HOME")
	if !filepath.IsAbs(sock) || !filepath.IsAbs(home) || !strings.HasPrefix(filepath.Base(home), scratchPrefix) {
		return 2
	}
	frames, err := os.OpenFile(filepath.Join(home, mpvFramesFile), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return 2
	}
	defer frames.Close()
	listener, err := net.Listen("unix", sock)
	if err != nil {
		return 2
	}
	defer listener.Close()
	go func() {
		time.Sleep(5 * time.Minute)
		os.Exit(0)
	}()
	conn, err := listener.Accept()
	if err != nil {
		return 2
	}
	defer conn.Close()
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64*1024), maxOutput)
	for lines.Scan() {
		if strings.Contains(lines.Text(), `"loadfile"`) {
			frames.WriteString("frame\n")
		}
	}
	return 0
}
