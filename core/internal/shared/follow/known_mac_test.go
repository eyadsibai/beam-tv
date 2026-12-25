package follow

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"
)

// byMAC has l's den be of a kind that gives no id: only its MAC address tells it apart.
func (l *lan) byMAC(t *testing.T, name string) *Known {
	k := l.known(t, name)
	k.Kind, k.ID, k.ByMAC = "denon-avr", nil, true
	return k
}

func TestKnownByItsMACAddressAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		now    map[string]at
		status bool
		host   string
		err    error
		looked int
	}{
		"there":                          {now: map[string]at{was: {mac: itsMAC}}, host: was},
		"there, its MAC address unseen":  {now: map[string]at{was: {}}, host: was},
		"another there":                  {now: map[string]at{was: {mac: otherMAC}}, err: ErrAnother, looked: 1},
		"another there, for status":      {now: map[string]at{was: {mac: otherMAC}}, status: true, err: ErrAnother},
		"moved":                          {now: map[string]at{is: {mac: itsMAC}}, host: is, looked: 1},
		"moved, another there":           {now: map[string]at{was: {mac: otherMAC}, is: {mac: itsMAC}}, host: is, looked: 1},
		"moved, for status":              {now: map[string]at{is: {mac: itsMAC}}, status: true, host: was},
		"another elsewhere":              {now: map[string]at{is: {mac: otherMAC}}, host: was, looked: 1},
		"one elsewhere that isn't known": {now: map[string]at{is: {}}, host: was, looked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			sandbox(t)
			l := &lan{devices: map[string]at{was: {mac: itsMAC}}}
			if h, err := l.byMAC(t, "den").Where(context.Background(), true); h != was || err != nil {
				t.Fatalf("the first time: %q, %v", h, err)
			}
			l.devices = tc.now
			k := l.byMAC(t, "den")
			var knocked []string
			k.Knock = func(_ context.Context, host string) bool {
				knocked = append(knocked, host)
				_, there := l.devices[host]
				return there
			}
			h, err := k.Where(context.Background(), !tc.status)
			if !errors.Is(err, tc.err) || err == nil && h != tc.host || l.looked != tc.looked {
				t.Errorf("%q, %v, looked %d times", h, err, l.looked)
			}
			if h == is && !slices.Equal(l.saved, []string{was + ">" + is}) {
				t.Errorf("saved %q", l.saved)
			}
			// It may take one connection at a time: none for a status, and none to another device elsewhere
			if tc.status && len(knocked) != 0 || h != is && slices.Contains(knocked, is) {
				t.Errorf("connected to %q", knocked)
			}
		})
	}
}

func TestKnownByItsMACAddressInSetup(t *testing.T) {
	sandbox(t)
	ctx := context.Background()
	l := &lan{devices: map[string]at{was: {mac: itsMAC}, is: {mac: otherMAC}, "192.0.2.13": {mac: itsMAC}, "192.0.2.14": {}}}
	k := l.byMAC(t, "den")
	if same, told := k.Is(ctx, was); same || told {
		t.Error("it's told before it's known")
	}
	k.Learn(ctx)
	for host, w := range map[string][2]bool{was: {true, true}, is: {false, true}, "192.0.2.13": {true, true}, "192.0.2.14": {}} {
		if same, told := k.Is(ctx, host); same != w[0] || told != w[1] {
			t.Errorf("%s: the same %v, told %v", host, same, told)
		}
	}
}

// A device whose MAC address is in its settings needs nothing else saved, and is told by that from the start.
func TestKnownByTheMACAddressInItsSettings(t *testing.T) {
	sandbox(t)
	l := &lan{devices: map[string]at{was: {otherMAC, otherMAC}, is: {itsMAC, itsMAC}}}
	k := l.known(t, "den")
	k.MAC = itsMAC
	if h, err := k.Where(context.Background(), true); h != is || err != nil || !slices.Equal(l.saved, []string{was + ">" + is}) {
		t.Errorf("%q, %v, saved %q", h, err, l.saved)
	}
	if _, err := os.Stat(k.file()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("it's saved here too: %v", err)
	}
}
