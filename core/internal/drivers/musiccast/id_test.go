package musiccast

import (
	"context"
	"strconv"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestID(t *testing.T) {
	for name, tc := range map[string]struct {
		reply string
		id    string
		said  bool
	}{
		"its own":       {ok(`{"response_code": 0, "model_name": "WX-010", "device_id": "00A0DE123456"}`), "00A0DE123456", true},
		"an older one":  {ok(`{"response_code": 0, "model_name": "WX-010", "system_id": "0B587073"}`), "", true},
		"not text":      {ok(`{"response_code": 0, "device_id": 12}`), "", true},
		"one too long":  {ok(`{"response_code": 0, "device_id": "0123456789012345678901234567890123456789012345678901234567890123456789"}`), "", true},
		"it refuses":    {ok(`{"response_code": 5}`), "", false},
		"it's not one":  {ok(`<html>`), "", false},
		"nothing there": {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := serve(t, map[string]string{"system/getDeviceInfo": tc.reply})
			c := device.SpeakerConfig{Host: "127.0.0.1", Fields: map[string]string{"port": strconv.Itoa(s.port), "zone": "zone2"}}
			if id, said := ID(context.Background(), c); id != tc.id || said != tc.said {
				t.Errorf("%q, %v", id, said)
			}
		})
	}
}
