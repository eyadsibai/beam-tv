//go:build linux || darwin

package emulator

import (
	"encoding/xml"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const rokuPort = 8060
const ssdpMulticast = "239.255.255.250"

func rokuState(t *testing.T) map[string]any {
	t.Helper()
	return State(t, Roku, rokuPort)
}

func rokuSet(t *testing.T, changes map[string]any) {
	t.Helper()
	Set(t, Roku, rokuPort, changes)
}

func rokuReady(t *testing.T) {
	t.Helper()
	Need(t, Roku, rokuPort)
	t.Cleanup(func() {
		rokuSet(t, map[string]any{"kind": "tv", "control": "enabled", "power": "PowerOn", "ssdp": true})
	})
	rokuSet(t, map[string]any{"clear": true, "kind": "tv", "control": "enabled", "power": "PowerOn", "ssdp": true, "app": "", "text": ""})
}

type ssdpAnswer struct {
	ip      string
	headers map[string]string
}

func msearch(t *testing.T, service, destination string, wait time.Duration) []ssdpAnswer {
	t.Helper()
	guard(t)
	if destination != ssdpMulticast && destination != Roku {
		t.Fatalf("not an emulator SSDP destination: %q", destination)
	}
	computer := net.ParseIP(Computer).To4()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: computer})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	raw, err := conn.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var optionErr error
	if err := raw.Control(func(fd uintptr) {
		optionErr = syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, [4]byte(computer))
		if optionErr == nil {
			optionErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL, 2)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if optionErr != nil {
		t.Fatal(optionErr)
	}
	if err := conn.SetDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	message := fmt.Sprintf("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: %s\r\n\r\n", service)
	if _, err := conn.WriteToUDP([]byte(message), &net.UDPAddr{IP: net.ParseIP(destination), Port: 1900}); err != nil {
		t.Fatal(err)
	}
	var found []ssdpAnswer
	var buf [4096]byte
	for {
		n, from, err := conn.ReadFromUDP(buf[:])
		if e, ok := err.(net.Error); ok && e.Timeout() {
			return found
		}
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(buf[:n]), "\r\n")
		headers := map[string]string{}
		for _, line := range lines[1:] {
			if line != "" {
				k, v, _ := strings.Cut(line, ":")
				headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
		found = append(found, ssdpAnswer{from.IP.String(), headers})
	}
}

func rokuIPs(found []ssdpAnswer) []string {
	ips := make([]string, 0, len(found))
	for _, answer := range found {
		ips = append(ips, answer.ip)
	}
	return ips
}

const ssdpWait = 2500 * time.Millisecond

func TestRokuMulticastOnlyRokuAnswersECP(t *testing.T) {
	rokuReady(t)
	found := msearch(t, "roku:ecp", ssdpMulticast, ssdpWait)
	if !reflect.DeepEqual(rokuIPs(found), []string{Roku}) {
		t.Fatalf("unexpected SSDP answers: %+v", found)
	}
	for k, want := range map[string]string{"location": "http://" + Roku + ":8060/", "usn": "uuid:roku:ecp:X00000SIM001", "st": "roku:ecp"} {
		if got := found[0].headers[k]; got != want {
			t.Errorf("SSDP %s = %q, want %q", k, got, want)
		}
	}
}

func TestRokuUnicastAndSSDPAll(t *testing.T) {
	rokuReady(t)
	if got := rokuIPs(msearch(t, "roku:ecp", Roku, ssdpWait)); !slices.Equal(got, []string{Roku}) {
		t.Fatalf("unicast answers = %v", got)
	}
	if got := rokuIPs(msearch(t, "ssdp:all", ssdpMulticast, ssdpWait)); !slices.Contains(got, Roku) {
		t.Fatalf("SSDP all answers = %v", got)
	}
}

func TestRokuStandbyAndControlDisabledStillAnswersDiscovery(t *testing.T) {
	rokuReady(t)
	rokuSet(t, map[string]any{"power": "DisplayOff", "control": "disabled"})
	if got := rokuIPs(msearch(t, "roku:ecp", ssdpMulticast, ssdpWait)); !slices.Equal(got, []string{Roku}) {
		t.Fatalf("standby answers = %v", got)
	}
	rokuSet(t, map[string]any{"ssdp": false})
	if found := msearch(t, "roku:ecp", ssdpMulticast, time.Second); len(found) != 0 {
		t.Fatalf("disabled SSDP answered: %+v", found)
	}
}

func TestRokuECPFromThisComputer(t *testing.T) {
	rokuReady(t)
	code, _, body := Request(t, Roku, rokuPort, "GET", "/query/device-info", nil)
	if code != 200 {
		t.Fatalf("device-info returned %d: %s", code, body)
	}
	var info struct {
		IsTV  string `xml:"is-tv"`
		Power string `xml:"power-mode"`
	}
	if err := xml.Unmarshal(body, &info); err != nil {
		t.Fatal(err)
	}
	if info.IsTV != "true" || info.Power != "PowerOn" {
		t.Fatalf("device info = %+v", info)
	}
	path := "/launch/837?contentId=dQw4w9WgXcQ&mediaType=live"
	code, _, body = Request(t, Roku, rokuPort, "POST", path, []byte{})
	if code != 200 {
		t.Fatalf("launch returned %d: %s", code, body)
	}
	state := rokuState(t)
	if state["app"] != "837" {
		t.Fatalf("launched app = %v", state["app"])
	}
	requests, ok := state["requests"].([]any)
	if !ok || len(requests) == 0 || requests[len(requests)-1] != "POST "+path {
		t.Fatalf("requests = %#v", state["requests"])
	}
}
