package lgtv

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/config"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The commands that don't hold an SSAP connection: on (Wake-on-LAN), cast, devmode.

var notHex = regexp.MustCompile(`[^0-9a-fA-F]`)

// wolPacket is the magic packet for mac.
func wolPacket(mac string) ([]byte, error) {
	raw := notHex.ReplaceAllString(mac, "")
	if len(raw) != 12 {
		return nil, fmt.Errorf("invalid MAC address: %s", py.Repr(mac))
	}
	b, _ := hex.DecodeString(raw)
	p := make([]byte, 0, 102)
	for i := 0; i < 6; i++ {
		p = append(p, 0xff)
	}
	for i := 0; i < 16; i++ {
		p = append(p, b...)
	}
	return p, nil
}

// sendWOL broadcasts a magic packet to 255.255.255.255 and host's /24 broadcast, ports 9 and 7.
func sendWOL(mac, host string) {
	packet, err := wolPacket(mac)
	if err != nil {
		die(err.Error())
	}
	targets := map[string]bool{"255.255.255.255": true}
	if strings.Count(host, ".") == 3 {
		targets[host[:strings.LastIndexByte(host, '.')]+".255"] = true
	}
	var sorted []string
	for t := range targets {
		sorted = append(sorted, t)
	}
	sort.Strings(sorted)
	lc := net.ListenConfig{Control: func(network, address string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
		})
		if err != nil {
			return err
		}
		return serr
	}}
	pc, err := lc.ListenPacket(context.Background(), "udp4", ":0")
	if err != nil {
		die(fmt.Sprintf("can't send the wake packet: %v", err))
	}
	defer pc.Close()
	for _, t := range sorted {
		for _, port := range []int{9, 7} {
			addr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(t, fmt.Sprint(port)))
			if err == nil {
				_, err = pc.WriteTo(packet, addr)
			}
			if err != nil {
				msg := err.Error()
				if s, ok := py.OSError(err); ok {
					msg = s
				}
				die(fmt.Sprintf("can't send the wake packet: %s", msg))
			}
		}
	}
}

func cmdOn(args []string) {
	conf := loadConf()
	if hostOverridden() && os.Getenv("LGTV_HOST") != conf.host {
		die(fmt.Sprintf("Wake-on-LAN needs the MAC address of the TV at %s, which is only "+
			"saved for the configured TV (LGTV_HOST points elsewhere)", os.Getenv("LGTV_HOST")))
	}
	if conf.mac == "" {
		die("no MAC address saved yet; run any lgtv command once while the TV is on")
	}
	sendWOL(conf.mac, conf.host)
	fmt.Println("wake packet sent (needs TV setting: General > Devices > TV Management/Mobile TV On > Turn on via Wi-Fi)")
}

func cmdCast(args []string) {
	if len(args) == 0 {
		die("usage: lgtv cast <file|dir|url>...   (see: cast --help)")
	}
	path, err := exec.LookPath("cast")
	if err == nil {
		err = syscall.Exec(path, append([]string{"cast", "play"}, args...), os.Environ())
	}
	var errno syscall.Errno
	why := "No such file or directory"
	if errors.As(err, &errno) {
		why = py.Strerror(errno)
	} else if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		why = py.Strerror(syscall.ENOENT)
	}
	die(fmt.Sprintf("can't run cast, Beam's player (%s); is Beam installed? (see: beam doctor)", why))
}

// ---------- LG Developer Mode session renewal ----------
// Sideloaded apps like moonlight-tv live under LG Developer Mode, whose 1000-hour session
// expires unless ResetDevModeSession.dev is called with the TV's token now and then. That
// call goes to LG's servers, so the weekly timer renews it even when the TV is off.

const (
	devmodeCheck = "https://developer.lge.com/secure/CheckDevModeSession.dev"
	devmodeReset = "https://developer.lge.com/secure/ResetDevModeSession.dev"
)

func devmodeFile() string { return secret("devmode-token") }

func loadDevmodeToken() string {
	if tok := py.Strip(os.Getenv("LGTV_DEVMODE_TOKEN")); tok != "" {
		return tok
	}
	data, err := os.ReadFile(devmodeFile())
	if err != nil {
		return ""
	}
	return py.Strip(string(data))
}

var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,}$`)

func saveDevmodeToken(tok string) {
	tok = py.Strip(tok)
	if !tokenRe.MatchString(tok) {
		die("that doesn't look like an LG Developer Mode sessionToken")
	}
	if err := config.WritePrivate(devmodeFile(), []byte(tok+"\n")); err != nil {
		die(oserr(err, devmodeFile()))
	}
}

func devmodeCall(u, tok string) string {
	text, err := fetchText(u+"?"+urlencode([]kv{{"sessionToken", tok}}), nil, nil, 15*time.Second)
	var data *py.Object
	if err == nil {
		var v any
		if v, err = py.Load([]byte(text)); err == nil {
			if data = py.AsObject(v); data == nil {
				err = errors.New("not a JSON object")
			}
		} else {
			err = fmt.Errorf("Expecting value: %v", err)
		}
	}
	if err != nil {
		die(fmt.Sprintf("couldn't reach developer.lge.com (%v)", err))
	}
	if data.Get("result") != "success" {
		why := data.Get("errorMsg")
		if !py.Truthy(why) {
			why = data
		}
		die(fmt.Sprintf("LG refused the Developer Mode token (%s)", py.Str(why)))
	}
	if py.Truthy(data.Get("errorMsg")) {
		return py.Strip(py.Str(data.Get("errorMsg")))
	}
	return ""
}

// fetchDevmodeToken reads /var/luna/preferences/devmode_enabled over SSH, with webOS Dev
// Manager's saved device entry (~/.webos/ose/novacom-devices.json).
func fetchDevmodeToken() {
	home := pathStr(os.Getenv("HOME"))
	nova := filepath.Join(home, ".webos", "ose", "novacom-devices.json")
	data, err := os.ReadFile(nova)
	var v any
	if err == nil {
		v, err = py.Load(data)
	}
	if err != nil {
		die(fmt.Sprintf("no webOS Dev Manager devices in %s; add the TV in `lgtv devmode gui` first, "+
			"or pass the token directly with `lgtv devmode set <token>`", nova))
	}
	devices, ok := v.([]any)
	if !ok || len(devices) == 0 {
		die(fmt.Sprintf("%s has no devices", nova))
	}
	want := loadConf().host
	dev := py.AsObject(devices[0])
	for _, d := range devices {
		if h, ok := py.AsObject(d).Get("host").(string); ok && h == want {
			dev = py.AsObject(d)
			break
		}
	}
	if dev == nil {
		die(fmt.Sprintf("%s has no devices", nova))
	}
	host := ""
	if py.Truthy(dev.Get("host")) {
		host = py.Str(dev.Get("host"))
	} else {
		host = tvHost()
	}
	port := "9922"
	if py.Truthy(dev.Get("port")) {
		port = py.Str(dev.Get("port"))
	}
	user := "prisoner"
	if py.Truthy(dev.Get("username")) {
		user = py.Str(dev.Get("username"))
	}
	keyName := ""
	if pk := py.AsObject(dev.Get("privateKey")); pk != nil {
		if pk.Has("openSsh") {
			keyName = py.Str(pk.Get("openSsh"))
		}
	} else if py.Truthy(dev.Get("privateKey")) {
		keyName = py.Str(dev.Get("privateKey"))
	}
	if keyName == "" {
		name := any(host)
		if dev.Has("name") {
			name = dev.Get("name")
		}
		die(fmt.Sprintf("device %s in %s has no SSH privateKey", py.ValueRepr(name), nova))
	}
	keyPath := pathStr(expandUser(keyName))
	if !filepath.IsAbs(keyPath) {
		keyPath = filepath.Join(home, ".ssh", keyName)
	}
	if _, err := os.Stat(keyPath); err != nil {
		die(fmt.Sprintf("SSH key %s not found", keyPath))
	}
	passphrase := ""
	if py.Truthy(dev.Get("passphrase")) {
		passphrase = py.Str(dev.Get("passphrase"))
	}
	tmp, err := os.MkdirTemp("", "")
	if err != nil {
		die(err.Error())
	}
	// Copy the key with 0600 permissions in case webos-dev-manager left it readable to others
	tmpKey := filepath.Join(tmp, "id_tv")
	keyData, err := os.ReadFile(keyPath)
	if err == nil {
		err = os.WriteFile(tmpKey, keyData, 0o600)
	}
	if err != nil {
		os.RemoveAll(tmp)
		die(oserr(err, keyPath))
	}
	env := os.Environ()
	if passphrase != "" {
		ask := filepath.Join(tmp, "askpass.sh")
		os.WriteFile(ask, []byte("#!/bin/sh\nprintf '%s\\n' \"$LGTV_SSH_PASS\"\n"), 0o700)
		display := os.Getenv("DISPLAY")
		if display == "" {
			display = ":0"
		}
		env = append(env, "SSH_ASKPASS="+ask, "SSH_ASKPASS_REQUIRE=force", "LGTV_SSH_PASS="+passphrase, "DISPLAY="+display)
	}
	// webOS Developer Mode runs an older Dropbear SSH server with legacy ssh-rsa keys
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	cmd := exec.CommandContext(ctx, "ssh", "-p", port, "-i", tmpKey,
		"-o", "IdentitiesOnly=yes",
		// Older OpenSSH (8.x) refuses options it doesn't know
		"-o", "IgnoreUnknown=RequiredRSASize,PubkeyAcceptedAlgorithms,PubkeyAcceptedKeyTypes",
		"-o", "HostKeyAlgorithms=+ssh-rsa",
		"-o", "PubkeyAcceptedKeyTypes=+ssh-rsa",
		"-o", "PubkeyAcceptedAlgorithms=+ssh-rsa",
		"-o", "KexAlgorithms=+diffie-hellman-group14-sha1,diffie-hellman-group1-sha1",
		"-o", "RequiredRSASize=1024",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=8",
		user+"@"+host, "cat /var/luna/preferences/devmode_enabled")
	cmd.Env = env
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	cancel()
	os.RemoveAll(tmp)
	var ee *exec.ExitError
	if runErr != nil && !errors.As(runErr, &ee) && ctx.Err() == nil {
		die(fmt.Sprintf("can't run ssh (%v)", runErr))
	}
	if runErr != nil || py.Strip(stdout.String()) == "" {
		lines := py.SplitLines(py.Strip(stderr.String()))
		why := "SSH failed"
		if len(lines) > 0 {
			why = lines[len(lines)-1]
		}
		die(fmt.Sprintf("couldn't read token from %s:%s (%s); is the TV on with Developer Mode Key Server active?", host, port, why))
	}
	saveDevmodeToken(py.Strip(stdout.String()))
}

func cmdDevmode(args []string) {
	quiet := false
	var rest []string
	for _, a := range args {
		if a == "--quiet" {
			quiet = true
		} else {
			rest = append(rest, a)
		}
	}
	sub := "renew"
	if len(rest) > 0 {
		sub = rest[0]
	}
	switch sub {
	case "gui":
		exe := ""
		for _, b := range []string{"webos-dev-manager", "dev-manager-desktop"} {
			if p, err := exec.LookPath(b); err == nil {
				exe = p
				break
			}
		}
		if exe == "" {
			die("webos-dev-manager isn't installed (run: just switch)")
		}
		cmd := exec.Command(exe)
		cmd.Env = append(os.Environ(), "WEBKIT_DISABLE_DMABUF_RENDERER=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			die(err.Error())
		}
		cmd.Process.Release()
		return
	case "set":
		if len(rest) != 2 {
			die("usage: lgtv devmode set <sessionToken>")
		}
		saveDevmodeToken(rest[1])
		sub = "renew"
	case "fetch":
		fetchDevmodeToken()
		sub = "renew"
	}
	if sub != "renew" && sub != "status" {
		die("usage: lgtv devmode [renew [--quiet] | status | fetch | set <token> | gui]")
	}
	tok := loadDevmodeToken()
	if tok == "" {
		if quiet {
			return
		}
		die("no Developer Mode token saved; run `lgtv devmode fetch` (after adding the TV in `lgtv devmode gui`) " +
			"or `lgtv devmode set <token>`")
	}
	if sub == "renew" {
		devmodeCall(devmodeReset, tok)
		left := devmodeCall(devmodeCheck, tok)
		fmt.Printf("Developer Mode session renewed (%s remaining)\n", left)
	} else {
		left := devmodeCall(devmodeCheck, tok)
		fmt.Printf("Developer Mode session: %s remaining\n", left)
	}
}
