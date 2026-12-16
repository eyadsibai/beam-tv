//go:build linux || darwin

package lg

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
)

const (
	peeking = "watching the TV; close the window or press Ctrl+C to stop\n"
	black   = "note: the screenshot is black: the TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) from screenshots\n"
)

// fakeMPV stands in for mpv: it binds --input-ipc-server, accepts one frame, replies
// success, and closes so beam peek exits cleanly.
func fakeMPV(args []string) int {
	var sock string
	for _, a := range args {
		if s, ok := strings.CutPrefix(a, "--input-ipc-server="); ok {
			sock = s
		}
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mpv:", err)
		return 1
	}
	defer l.Close()
	conn, err := l.Accept()
	if err != nil {
		return 1
	}
	defer conn.Close()
	for lines := bufio.NewScanner(conn); lines.Scan(); {
		if strings.Contains(lines.Text(), "loadfile") {
			_, _ = conn.Write([]byte("{\"request_id\": 0, \"error\": \"success\"}\n"))
			return 0
		}
	}
	return 0
}

func TestPeek_ReadsTheIntervalAsPythonDoes(t *testing.T) {
	h := newTV(t)
	h.Install("mpv")

	// float() takes any script's digits, and NaN with a sign: max(0.3, nan) is 0.3.
	t.Run("Valid", func(t *testing.T) {
		h.sim.Set(to{"screenshot": []int{0, 0, 0}})
		for _, arg := range []string{"٠.٣", "-nan", "+NaN"} {
			h.Beam("peek", arg).Want(0, "", peeking+black)
		}
	})

	// ASCII separators \x1c-\x1f are not float() whitespace.
	t.Run("ControlSeparators", func(t *testing.T) {
		for _, arg := range []string{"\x1c1", "\x1f1"} {
			h.Beam("peek", arg).Want(1, "", "lgtv: usage: beam tv peek [seconds between frames]\n")
		}
	})
}

func TestDevMode_ARefusalNeverSaysTheToken(t *testing.T) {
	h := newTV(t)
	const token = "abcdEFGH1234_-"
	h.sim.Set(to{"devmode_token": token, "devmode_echo": true})
	h.with("LGTV_DEVMODE_URL=http://"+h.host+":1817", "LGTV_DEVMODE_TOKEN=otherToken123").
		Beam("devmode", "status").
		Want(1, "", "lgtv: LG refused the Developer Mode token (Invalid session token ... (sessionToken=...))\n")
}

func TestDevMode_BadTokensAndUsage(t *testing.T) {
	h := newTV(t)
	url := "LGTV_DEVMODE_URL=http://" + h.host + ":1817"
	tokenPath := h.Path("config/beam/keys/living.lg-devmode-token")

	t.Run("SetAndUsage", func(t *testing.T) {
		for _, tok := range []string{"short", "has space in it", "semi;colon;s"} {
			h.Beam("devmode", "set", tok).Want(1, "", "lgtv: that doesn't look like an LG Developer Mode sessionToken\n")
		}
		h.Beam("devmode", "set").Want(1, "", "lgtv: usage: beam tv devmode set <sessionToken>\n")
		h.Beam("devmode", "frob").Want(1, "", "lgtv: usage: beam tv devmode [renew [--quiet] | status | fetch | set <token> | gui]\n")
		h.Beam("devmode", "gui").Want(1, "", "lgtv: webos-dev-manager isn't installed (run: just switch)\n")
		if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
			t.Errorf("token file exists after bad set/usage: err=%v", err)
		}
	})

	t.Run("EnvAndFileTokens", func(t *testing.T) {
		for _, tok := range []string{"short", "other Tok+en/1&2", `bad\tok/123`, "toké123456"} {
			h.with(url, "LGTV_DEVMODE_TOKEN="+tok).Beam("devmode", "status").
				Want(1, "", "lgtv: LGTV_DEVMODE_TOKEN doesn't look like an LG Developer Mode token; "+
					"unset LGTV_DEVMODE_TOKEN or set it to the token\n")
		}
		h.File("config/beam/keys/living.lg-devmode-token", "bad\\tok/123\n", 0o600)
		h.with(url).Beam("devmode", "status").
			Want(1, "", fmt.Sprintf("lgtv: %s doesn't look like an LG Developer Mode token; "+
				"run `beam tv devmode fetch` (after adding the TV in `beam tv devmode gui`) "+
				"or `beam tv devmode set <token>`\n", tokenPath))
		must(t, os.Remove(tokenPath))
		if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
			t.Errorf("token file still exists: err=%v", err)
		}
	})
}
