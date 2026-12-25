package denonavr

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
)

func TestMain(m *testing.M) {
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func receiver(t *testing.T) (*Speaker, *denonavr.Sim) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{"CONFIG", "STATE", "CACHE", "RUNTIME", "DATA"} {
		path := filepath.Join(home, strings.ToLower(dir))
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_"+dir+"_HOME", path)
		if dir == "RUNTIME" {
			t.Setenv("XDG_RUNTIME_DIR", path)
		}
	}
	sim, err := denonavr.Start(denonavr.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sim.Close)
	return &Speaker{info: device.Info{Kind: "denon-avr", Name: "avr", Host: sim.Host()}, port: sim.Port()}, sim
}

func TestProbeRequiresPowerAndVolume(t *testing.T) {
	s, sim := receiver(t)
	ip := netip.MustParseAddr(sim.Host())
	if !Probe(context.Background(), ip, s.port) {
		t.Fatal("valid AVR wasn't recognized")
	}
	if got := sim.State().Calls; strings.Join(got, ",") != "PW?,MV?" {
		t.Fatalf("probe mutated or asked unexpected commands: %v", got)
	}
	sim.Reply("MV?", "MV999\r")
	if Probe(context.Background(), ip, s.port) {
		t.Fatal("unrelated service with invalid volume was recognized")
	}
}

func TestReceiverLinkedOffDoesNotContactBusyReceiver(t *testing.T) {
	s, sim := receiver(t)
	ctx := context.Background()
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	state := sim.State()
	state.Power = false
	sim.Set(state)
	if err := s.LinkPower(ctx, link, true); err != nil {
		t.Fatal(err)
	}
	before := len(sim.State().Calls)
	sim.Busy(true)
	if err := s.LinkPower(ctx, link, false); err != nil {
		t.Fatal("linked off tried to contact the busy receiver")
	}
	sim.Busy(false)
	if err := s.LinkPower(ctx, link, false); err != nil {
		t.Fatal(err)
	}
	if !sim.State().Power || len(sim.State().Calls) != before {
		t.Fatal("linked off contacted or powered down the receiver")
	}
}

func TestReceiverLinkedOffLeavesManualPowerAlone(t *testing.T) {
	s, sim := receiver(t)
	ctx := context.Background()
	first := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	other := first
	other.TVHost = "127.0.0.3"
	state := sim.State()
	state.Power = false
	sim.Set(state)
	if err := s.LinkPower(ctx, first, true); err != nil {
		t.Fatal(err)
	}
	before := len(sim.State().Calls)
	if err := s.LinkPower(ctx, other, false); err != nil {
		t.Fatal(err)
	}
	if !sim.State().Power || len(sim.State().Calls) != before {
		t.Fatal("another TV's off reached the receiver")
	}
	if err := s.Power(ctx, true); err != nil {
		t.Fatal(err)
	}
	before = len(sim.State().Calls)
	if err := s.LinkPower(ctx, first, false); err != nil {
		t.Fatal(err)
	}
	if !sim.State().Power || len(sim.State().Calls) != before {
		t.Fatal("linked off interfered with the user's manual receiver power")
	}
}

func TestNativeVolumeWireBounds(t *testing.T) {
	for _, tc := range []struct {
		wire string
		want device.DecibelVolume
	}{{"00", device.DecibelVolume{HalfDB: -160, Minimum: true}}, {"005", device.DecibelVolume{HalfDB: -159}}, {"455", device.DecibelVolume{HalfDB: -69}}, {"80", device.DecibelVolume{}}, {"98", device.DecibelVolume{HalfDB: 36}}} {
		v, ok := parseVolume(tc.wire)
		if !ok || v != tc.want {
			t.Errorf("volume %q = %+v, %t", tc.wire, v, ok)
		}
		if got, err := wireVolume(v); err != nil || got != tc.wire {
			t.Errorf("round-trip %q = %q, %v", tc.wire, got, err)
		}
	}
	for _, invalid := range []string{"", "0", "80.5", "99", "985", "450", " 45", "4x", "4"} {
		if _, ok := parseVolume(invalid); ok {
			t.Errorf("accepted malformed volume %q", invalid)
		}
	}
}

func TestReceiverPacesAfterSlowReply(t *testing.T) {
	s, sim := receiver(t)
	sim.Delay("PW?", 120*time.Millisecond)
	if st, err := s.Status(context.Background()); err != nil || !st.Answered.Volume || !st.Answered.Mute {
		t.Fatalf("receiver dropped a command sent too soon after a delayed reply: %+v, %v", st, err)
	}
	if got := sim.State().Dropped; got != 0 {
		t.Fatalf("receiver dropped %d too-close commands", got)
	}
}

func TestReceiverWaitsAfterPowerOn(t *testing.T) {
	s, sim := receiver(t)
	st := sim.State()
	st.Power = false
	sim.Set(st)
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	if err := s.LinkPower(context.Background(), link, true); err != nil || sim.State().Input != "TV" {
		t.Fatalf("receiver was not ready for input selection after its wake: %v", err)
	}
	if sim.State().Dropped != 0 {
		t.Fatal("receiver dropped a command during the post-PWON interval")
	}
}

func TestReceiverManualFailureFollowedByReplacementNeverStandby(t *testing.T) {
	s, sim := receiver(t)
	ctx := context.Background()
	state := sim.State()
	state.Power = false
	sim.Set(state)
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	if err := s.LinkPower(ctx, link, true); err != nil {
		t.Fatal(err)
	}
	// A receiver can restart at the same endpoint after a failed
	// manual command. Linked off must leave the replacement alone.
	sim.Close()
	if err := s.Power(ctx, true); err == nil {
		t.Fatal("unreachable receiver accepted manual power")
	}
	restarted, err := denonavr.Start(denonavr.Options{Host: sim.Host(), Port: sim.Port()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.Close)
	if err := s.LinkPower(ctx, link, false); err != nil {
		t.Fatal(err)
	}
	if !restarted.State().Power || len(restarted.State().Calls) != 0 {
		t.Fatal("linked off contacted a replacement receiver")
	}
}

// Even a well-formed private record written by an earlier experimental
// implementation cannot establish continuity of an unauthenticated endpoint.
func TestReceiverLegacyPowerRecordsNeverAuthorizeStandby(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(fmt.Sprint(linked), func(t *testing.T) {
			s, sim := receiver(t)
			st := sim.State()
			st.Input = "TV"
			sim.Set(st)
			link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
			data, err := json.Marshal(map[string]any{"Link": link, "Receiver": s.info, "Port": s.port})
			if err != nil {
				t.Fatal(err)
			}
			key := sha256.Sum256([]byte(s.address()))
			path := filepath.Join(config.StateDir(), "denon-power", fmt.Sprintf("%x.json", key))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			target := path
			if linked {
				target = filepath.Join(t.TempDir(), "untrusted-claim")
			}
			if err := os.WriteFile(target, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if linked {
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.LinkPower(context.Background(), link, false); err != nil {
				t.Fatal(err)
			}
			if !sim.State().Power || len(sim.State().Calls) != 0 {
				t.Fatal("an old record authorized receiver standby")
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != string(data) {
				t.Fatal("linked off touched the old private record")
			}
		})
	}
}

func TestReceiverUnconfirmedRepeatWakeDoesNotAuthorizeStandby(t *testing.T) {
	s, sim := receiver(t)
	ctx := context.Background()
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	st := sim.State()
	st.Power = false
	sim.Set(st)
	if err := s.LinkPower(ctx, link, true); err != nil {
		t.Fatal(err)
	}
	sim.Busy(true)
	if err := s.LinkPower(ctx, link, true); err == nil {
		t.Fatal("repeat wake unexpectedly answered")
	}
	sim.Busy(false)
	if err := s.LinkPower(ctx, link, false); err != nil {
		t.Fatal(err)
	}
	if !sim.State().Power {
		t.Fatal("unconfirmed repeat wake authorized standby")
	}
}
