package discover

import (
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/denonavr"
	"testing"
)

func TestDenonAVRDiscoveryRequiresProtocolConfirmation(t *testing.T) {
	for _, maker := range []string{"Denon", "Marantz", "D&M Holdings Inc. - Denon"} {
		d := description{maker: maker, plays: true}
		if got := kindOf(&heard{}, map[int]bool{23: true}, d, nil); got != "denon-avr" {
			t.Errorf("verified %s receiver = %s", maker, got)
		}
		if got := kindOf(&heard{}, nil, d, nil); got == "denon-avr" {
			t.Errorf("manufacturer %s alone is not a protocol confirmation", maker)
		}
		d.heos = true
		if got := kindOf(&heard{}, map[int]bool{23: true}, d, nil); got != "heos" {
			t.Errorf("HEOS receiver no longer uses existing HEOS driver: %s", got)
		}
	}
	if got := kindOf(&heard{}, map[int]bool{23: true}, description{maker: "Other"}, nil); got == "denon-avr" {
		t.Error("unrelated port 23 was accepted as Denon")
	}
}
