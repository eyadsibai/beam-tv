package dlna

import (
	"context"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// Inventory is a direct read of the renderer and its volume controls. A
// renderer's answer says nothing about the TV's panel power or foreground app.
type Inventory struct {
	Playback string
	Volume   *int
	Muted    *bool
}

// ReadInventory asks the configured host, using unicast SSDP only. The two
// services are read independently so one absent service cannot hide the other.
func ReadInventory(ctx context.Context, host string) Inventory {
	var out Inventory
	port, err := readPort()
	if err != nil || host == "" {
		return out
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		ctrl, err := findService(ctx, host, AVT, port)
		if err != nil {
			return
		}
		if state := transportState(ctx, ctrl); state != "?" {
			out.Playback = state
		}
	}()
	go func() {
		defer wg.Done()
		ctrl, err := findService(ctx, host, RC, port)
		if err != nil {
			return
		}
		args := []arg{{"InstanceID", "0"}, {"Channel", "Master"}}
		if xml, err := soap(ctx, ctrl, RC, "GetVolume", args, 5*time.Second); err == nil {
			if v, ok := firstMatch(volumeRE, xml, func(r rune) bool { return py.DigitValue(r) >= 0 }); ok {
				n := clampVolume(digitsValue(v))
				out.Volume = &n
			}
		}
		if xml, err := soap(ctx, ctrl, RC, "GetMute", args, 5*time.Second); err == nil {
			if muted, err := parseMute(xml); err == nil {
				out.Muted = &muted
			}
		}
	}()
	wg.Wait()
	return out
}
