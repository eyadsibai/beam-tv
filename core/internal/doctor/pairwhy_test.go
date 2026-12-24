package doctor

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/androidtv"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/lg"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/samsung"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const denMAC = "tv.den.mac = \"02:00:00:00:00:01\"\n"

func den(kind string) string { return "tv.den.kind = \"" + kind + "\"\ntv.den.host = \"192.0.2.10\"\n" }

// A port that refuses has the likely cause that setup and pair give for it (#758).
func TestAPortThatRefusesHasTheKindsWords(t *testing.T) {
	const shut, noMAC = "The TV's address answers, but refuses the remote's port. Likely: ", " No MAC address is saved, so Rimokon can't wake it."
	for _, tc := range []struct {
		name, conf  string
		open        []int
		status      Status
		detail, fix string
	}{
		{"LG", den("lg") + denMAC, nil, Warn, shut + "LG Connect Apps (or Mobile TV On) is off, or the TV is in standby.",
			"turn the TV on, then check that setting under Network; rimokon setup if its address changed"},
		{"Android TV, no MAC saved", den("androidtv"), nil, Fail, shut + "the TV is in standby or still starting." + noMAC,
			"turn it on, wait a minute, and run it again; rimokon setup if its address changed"},
		{"Samsung", den("samsung") + denMAC, nil, Warn, shut + "the TV is still starting.", "wait a minute and run it again; rimokon setup if its address changed"},
		{"Samsung, only its remote's port", den("samsung"), []int{8001}, Warn, shut + "the TV is still starting." + noMAC,
			"wait a minute and run it again; rimokon setup if its address changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, tc.conf)
			l.InStandby = func(context.Context, *config.Dict) bool { return false }
			for _, port := range []int{3000, 3001, 6466, 8001, 8002} {
				at := "192.0.2.10:" + strconv.Itoa(port)
				if l.open[at] = slices.Contains(tc.open, port); !l.open[at] {
					l.fail[at] = syscall.ECONNREFUSED
				}
			}
			if got, want := l.check("tv den", "answers"), (Check{"tv den", tc.status, "answers", tc.detail, tc.fix}); got != want {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}
		})
	}
}

// Only a saved Samsung TV that answers is asked whether it's in standby, once.
func TestStandbyIsAskedOfASamsungOnly(t *testing.T) {
	for _, tc := range []struct {
		name, conf string
		open       string
		mac        string // what the neighbour cache has for the address
		standby    bool
		asked      int
		want       Check // the zero one: as before
	}{
		{"in standby", den("samsung") + denMAC, "8001", "", true, 1, Check{Status: Warn, Detail: "The TV is in standby.", Fix: "rimokon -t den tv on"}},
		{"in standby, no MAC saved", den("samsung"), "8001", "", true, 1,
			Check{Status: Warn, Detail: "The TV is in standby. No MAC address is saved, so Rimokon can't wake it.", Fix: "turn it on"}},
		{"on, or an odd answer", den("samsung") + denMAC, "8001", "", false, 1,
			Check{Status: OK, Detail: "192.0.2.10 accepts a TCP connection; device identity not checked"}},
		{"another device at its address", den("samsung") + denMAC, "8001", "02:00:00:00:00:99", true, 0, Check{}},
		{"its information port doesn't answer", den("samsung") + denMAC, "8002", "", true, 0, Check{}},
		{"an LG", den("lg") + denMAC, "3001", "", true, 0, Check{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, tc.conf)
			l.open["192.0.2.10:"+tc.open] = true
			l.macs["192.0.2.10"] = tc.mac
			asked := 0
			l.InStandby = func(ctx context.Context, tv *config.Dict) bool {
				if _, limited := ctx.Deadline(); !limited || tv.Value("name") != "den" {
					t.Errorf("asked of %s, with a time limit: %v", tv.Value("name"), limited)
				}
				asked++
				return tc.standby
			}
			got := l.check("tv den", "answers")
			if asked != tc.asked {
				t.Errorf("asked %d times", asked)
			}
			tc.want.Group, tc.want.Title = "tv den", "answers"
			if tc.want.Detail == "" {
				if got.Detail == "" || got.Detail == "The TV is in standby." {
					t.Errorf("got %+v", got)
				}
			} else if got != tc.want {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// The way to a TV is told only when it goes through something else than its own network, and
// nothing at its address answers or refuses: some reach theirs through a VPN on purpose (#758).
func TestTheWayToATVThatDidntPair(t *testing.T) {
	off := errors.New("no route to host")
	vpn := device.Way{Through: "wg0", Home: "wlan0"}
	silent := vpn
	silent.Silent = true
	for _, tc := range []struct {
		name, kind, addresses, dev string
		port                       int // the one that says something
		open                       bool
		want                       device.Way
	}{
		{"a VPN, and nothing answers", "lg", atHome, "wg0", 0, false, silent},
		{"a VPN, and its kind isn't known", "", atHome, "wg0", 0, false, silent},
		{"a VPN, and it answers", "lg", atHome, "wg0", 3000, true, vpn},
		{"a VPN, and its port refuses", "lg", atHome, "wg0", 3001, false, vpn},
		{"a VPN, and another kind's port answers", "", atHome, "wg0", 6466, true, vpn},
		{"at home", "lg", atHome, "wlan0", 0, false, device.Way{}},
		{"away", "lg", away, "tailscale0", 0, false, device.Way{}},
		{"no route", "lg", atHome, "", 0, false, device.Way{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, "")
			l.ip(tc.addresses, tc.dev)
			for _, ports := range tvPorts {
				for _, p := range ports {
					at := "192.0.2.10:" + strconv.Itoa(p)
					if l.fail[at] = off; p == tc.port {
						l.open[at], l.fail[at] = tc.open, syscall.ECONNREFUSED
					}
				}
			}
			if got := l.wayFor(context.Background(), tc.kind, "192.0.2.10"); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	l := newLab(t, "")
	l.ip(atHome, "wg0")
	for _, address := range []string{"", "tv.home.example", "127.0.0.9", "169.254.1.2"} {
		if got := l.wayFor(context.Background(), "lg", address); got != (device.Way{}) {
			t.Errorf("%q: %+v", address, got)
		}
	}
	if len(l.tried) != 0 {
		t.Errorf("knocked at %v", l.tried)
	}
}
