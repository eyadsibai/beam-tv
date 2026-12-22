package cli

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	proc "github.com/eyadsibai/beam-tv/core/internal/shared/command"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/web"
)

// beam web: the remote for phones and tablets (internal/web). Here are its options, the address it
// listens on, and what it prints. It starts with the settings in its environment, as all that beam
// runs does, but for the current TV and speaker: its commands find those for themselves.

const webUsage = "usage: beam web [-h] [--host HOST] [--port PORT] [--new-token]\n"

const webHelp = webUsage + `
A remote for phones and tablets on your network.

options:
  -h, --help   show this help message and exit
  --host HOST  address to listen on (default: this machine's LAN address)
  --port PORT  port to listen on (default: BEAM_WEB_PORT, or 8770)
  --new-token  make a new link; phones must open it again

Guest passes (run beam web first):
  --guest --tv NAME --expires DURATION --max-vol N
               give one TV a temporary, restricted remote link
  --guest-list  list active passes by ID
  --guest-revoke ID  end a pass immediately

The Send to TV browser extension and bookmarklet pair with the link this
prints, and send the page you're on to the TV through it (extension/README.md
in the repo).
`

type webOptions struct {
	help, newToken                bool
	host                          string
	port                          int // 0: the config's
	guestAction, guestTV, guestID string
	guestExpiry                   time.Duration
	guestMax                      int
	guestMaxSet                   bool
}

func parseWeb(args []string) (o webOptions, err error) {
	for len(args) > 0 {
		arg := args[0]
		name, value, joined := strings.Cut(arg, "=")
		args = args[1:]
		switch {
		case name == "-h" && !joined, name == "--help" && !joined:
			return webOptions{help: true}, nil
		case name == "--new-token" && !joined:
			o.newToken = true
		case (name == "--guest" || name == "--guest-list") && !joined:
			if o.guestAction != "" {
				return o, fmt.Errorf("choose one guest pass command")
			}
			o.guestAction = map[string]string{"--guest": "create", "--guest-list": "list"}[name]
		case name == "--tv" || name == "--expires" || name == "--max-vol" || name == "--guest-revoke":
			if !joined {
				if len(args) == 0 || strings.HasPrefix(args[0], "-") {
					return o, fmt.Errorf("argument %s: expected one argument", name)
				}
				value, args = args[0], args[1:]
			}
			switch name {
			case "--tv":
				o.guestTV = strings.TrimPrefix(value, "=")
				if o.guestTV == "" {
					return o, fmt.Errorf("--tv needs an exact TV name")
				}
			case "--expires":
				o.guestExpiry, err = time.ParseDuration(value)
				if err != nil || o.guestExpiry <= 0 {
					return o, fmt.Errorf("--expires must be a positive duration, such as 3h")
				}
			case "--max-vol":
				o.guestMax, err = strconv.Atoi(value)
				if err != nil || o.guestMax < 0 || o.guestMax > 100 {
					return o, fmt.Errorf("--max-vol must be 0 to 100")
				}
				o.guestMaxSet = true
			case "--guest-revoke":
				if o.guestAction != "" {
					return o, fmt.Errorf("choose one guest pass command")
				}
				o.guestAction = "revoke"
				o.guestID = value
			}
		case name == "--host" || name == "--port":
			if !joined {
				if len(args) == 0 || strings.HasPrefix(args[0], "-") {
					return o, fmt.Errorf("argument %s: expected one argument", name)
				}
				value, args = args[0], args[1:]
			}
			if name == "--host" {
				o.host = value
			} else if o.port, err = port(value); err != nil {
				return o, fmt.Errorf("argument --port: %w", err)
			}
		default:
			return o, fmt.Errorf("unrecognized arguments: %s", strings.Join(append([]string{arg}, args...), " "))
		}
	}
	if o.guestAction != "" && o.newToken {
		return o, fmt.Errorf("--new-token cannot be combined with guest commands")
	}
	if o.guestAction == "create" {
		if o.guestTV == "" || o.guestExpiry <= 0 || !o.guestMaxSet {
			return o, fmt.Errorf("--guest needs --tv, --expires and --max-vol")
		}
	} else if o.guestTV != "" || o.guestExpiry != 0 || o.guestMaxSet {
		return o, fmt.Errorf("--tv, --expires and --max-vol need --guest")
	}
	if o.guestAction == "revoke" && o.guestID == "" {
		return o, fmt.Errorf("--guest-revoke needs a pass ID")
	}
	return o, nil
}

func port(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("invalid int value: %s", py.Repr(s))
	}
	if n < 1 || n > 65535 {
		return 0, fmt.Errorf("must be 1 to 65535, not %d", n)
	}
	return n, nil
}

// webFirst is what needs no settings: the help, and options that are wrong.
func (b *beam) webFirst(args []string) (code int, done bool) {
	o, err := parseWeb(args)
	if err != nil {
		fmt.Fprintf(b.stderr, "%sbeam web: error: %s\n", webUsage, err)
		b.logErr = "wrong options"
		return 2, true
	}
	if o.help {
		fmt.Fprint(b.stdout, webHelp)
	}
	return 0, o.help
}

// web serves until it's stopped. tv is the name of the current TV.
func (b *beam) web(ctx context.Context, tv string, args []string) int {
	o, _ := parseWeb(args)
	if o.port == 0 {
		o.port = 8770
		if v := os.Getenv("BEAM_WEB_PORT"); v != "" {
			var err error
			if o.port, err = port(v); err != nil {
				return b.die("web.port (or BEAM_WEB_PORT): " + err.Error())
			}
		}
	}
	host := o.host
	if host == "" {
		host = lanAddress()
	}
	if o.guestAction != "" {
		return b.webGuest(ctx, host, o)
	}
	if b.wantTV == "" {
		tv = "" // it follows the current one
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(o.port)))
	if err != nil && !webRunsAt(host, o.port) {
		fmt.Fprintf(b.stderr, "beam web: can't listen on %s:%d (%s); try --port\n", host, o.port, proc.Why(err))
		b.logErr = "can't listen: " + proc.Why(err)
		return 1
	}
	// Only now the key, which is sure to be used: a new one signs every phone out
	token, kerr := web.LoadToken(o.newToken)
	if kerr != nil {
		if err == nil {
			l.Close()
		}
		return b.die("can't keep the link's key: " + config.Describe(kerr))
	}
	link := webLink(host, o.port, token.Get())
	if err != nil { // another beam web has the port
		// It reads the key's file for its next request: a new one has signed the phones out
		now := "."
		if o.newToken {
			now = ": it takes only this new link now, and every phone is signed out."
		}
		fmt.Fprintln(b.stdout, "beam web is already running"+now)
		b.showLink(ctx, link, "")
		return 0
	}
	b.serves = true
	s := &web.Server{Token: token, Beam: &web.Beam{Path: b.beamNow, TV: tv, Speaker: b.wantSp, Env: b.webEnv(tv),
		Scenes: filepath.Join(config.ConfigDir(), "scenes"), IsCommand: isCommand}}
	code := b.stoppably(ctx, func(ctx context.Context) int {
		served := make(chan error, 1)
		go func() { served <- s.Serve(ctx, l) }()
		b.showLink(ctx, link, " Ctrl+C stops it.")
		if runtime.GOOS == "linux" && ufwIsOn(ctx) {
			fmt.Fprintf(b.stdout, "The firewall (ufw) is on. If the phone can't open the page, allow your network, e.g.\n"+
				"  sudo ufw allow from 192.168.1.0/24 to any port %d proto tcp\n\n", o.port)
		}
		if err := <-served; err != nil {
			return b.die("beam web stopped: " + err.Error())
		}
		return 0
	})
	if b.endBy == syscall.SIGINT { // Ctrl+C is how it's meant to end
		b.endBy, b.logErr = 0, ""
		return 0
	}
	return code
}

// webEnv filters the selected TV and speaker from the server's child environment.
func (b *beam) webEnv(tv string) []string {
	var env []string
	for _, kv := range b.childEnv() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "BEAM_TV", "BEAM_TV_KIND", "BEAM_TV_HOST", "BEAM_SONOS", "BEAM_SONOS_HOST",
			"BEAM_SPEAKER", "BEAM_SPEAKER_KIND", "BEAM_SPEAKER_OPTS",
			"BEAM_ERRFILE":
		default:
			env = append(env, kv)
		}
	}
	if tv != "" {
		env = append(env, "BEAM_TV="+tv)
	}
	return env
}

// showLink prints the link, and its QR code. The link is the key to the remote, so qrencode gets
// it on stdin: any program on this computer can read a command's line.
func (b *beam) showLink(ctx context.Context, link, stops string) {
	fmt.Fprintf(b.stdout, "\nOpen this on your phone (on the same Wi-Fi):\n\n  %s\n\n", link)
	b.webQR(ctx, link)
	fmt.Fprint(b.stdout, "Keep the link to yourself: it's the key to the remote. On the phone, add the page to\n"+
		"the home screen. To send pages from a browser, paste it into the Send to TV extension.\n"+
		"`beam web --new-token` signs every phone and browser out."+stops+"\n\n")
}

func (b *beam) webQR(ctx context.Context, link string) {
	if qr, err := exec.LookPath("qrencode"); err == nil {
		c := exec.CommandContext(ctx, qr, "-t", "ANSIUTF8", "-m", "2")
		c.Stdin, c.Stdout, c.Stderr = strings.NewReader(link), b.stdout, b.stderr
		c.Run()
	}
}

// lanAddress is the address that other devices on the network reach this computer at.
func lanAddress() string {
	c, err := netdial.Dialer{}.DialContext(context.Background(), "udp4", "192.0.2.1:9") // TEST-NET: nothing is sent, it only picks a route
	if err != nil {
		return "127.0.0.1"
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

// webLink is the link that a phone opens: an address that stands for every one of this computer's
// becomes the LAN's.
func webLink(host string, port int, token string) string {
	if everyAddress(host) {
		host = lanAddress()
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/?t=" + token
}

func everyAddress(host string) bool { return host == "0.0.0.0" || host == "::" }

// webRunsAt says whether a beam web answers there (the one that has the port).
func webRunsAt(host string, port int) bool {
	switch host {
	case "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	c := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: netdial.Dialer{}.DialContext, DisableKeepAlives: true}} // no proxy
	r, err := c.Get("http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/icon.svg")
	if err != nil {
		return false
	}
	r.Body.Close()
	return strings.HasPrefix(r.Header.Get("Server"), web.Name)
}
