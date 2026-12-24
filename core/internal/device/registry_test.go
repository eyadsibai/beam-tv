package device

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// A test in a package that doesn't link a kind's driver must hear of it: "can't do anything" isn't
// what Rimokon says of that kind. This package links none.
func TestAskingForAKindWithoutItsDriver(t *testing.T) {
	stops := func(what, kind string, ask func(string)) {
		defer func() {
			if recover() == nil {
				t.Errorf("%s(%q) says nothing of the missing driver", what, kind)
			}
		}()
		ask(kind)
	}
	for _, kind := range config.OwnKinds {
		stops("Has", kind, func(k string) { Has(k) })
		stops("About", kind, func(k string) { About(k) })
		stops("PairAdviceFor", kind, func(k string) { PairAdviceFor(k, PairDenied) })
	}
	for _, kind := range config.OwnSpeakerKinds {
		stops("HasSpeaker", kind, func(k string) { HasSpeaker(k) })
	}
	for _, kind := range []string{"", "toaster"} { // kinds that nobody has: nothing is known
		if Has(kind) || HasSpeaker(kind) || About(kind).New != nil || About(kind).PairWords != nil {
			t.Errorf("%q is known", kind)
		}
	}
}
