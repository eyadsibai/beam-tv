package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/mqtt"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// What was approved is the TV paired then. Pairing with another one under the same name and at the
// same address asks for a new review, whatever the kind keeps of a pairing.
func TestMQTTNewPairingNeedsANewReview(t *testing.T) {
	for _, c := range []struct{ kind, file string }{{"lg", "client-key"}, {"samsung", "token"}, {"androidtv", "fingerprint"}} {
		t.Run(c.kind, func(t *testing.T) {
			sandbox(t, fmt.Sprintf("[tv.den]\nkind='%s'\nhost='127.0.0.1'\n", c.kind))
			save := func(digit string) {
				t.Helper()
				if err := config.WritePrivate(pair.Path(c.kind, "den", c.file), []byte(strings.Repeat(digit, 64))); err != nil {
					t.Fatal(err)
				}
			}
			save("a")
			d := exported(t, mqtt.Export{Kind: "tv", Name: "den"})[0].Device
			was := d.Revision()
			save("a")
			if d.Revision() != was {
				t.Error("the same pairing counts as another")
			}
			save("b")
			if d.Revision() == was {
				t.Error("a new pairing inherited the approval")
			}
		})
	}
}

// An Android TV paired before Rimokon kept its fingerprint gets one the next time it's used. The bridge
// would do that itself, right after the review, and take it for a new pairing.
func TestMQTTAndroidTVThatIsNotKnownYetIsNotApproved(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='androidtv'\nhost='127.0.0.1'\n")
	_, err := mqttTargets(mqtt.Profile{Export: []mqtt.Export{{Kind: "tv", Name: "den"}}})
	if err == nil || !strings.Contains(err.Error(), "rimokon pair") {
		t.Errorf("approved a TV that can't be told from another: %v", err)
	}
}
