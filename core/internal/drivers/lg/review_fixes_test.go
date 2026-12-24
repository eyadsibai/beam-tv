package lg

import (
	"errors"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

func TestPipePointerDeltaMustFitInt(t *testing.T) {
	for _, arg := range []string{"1e30", "-1e30", "9223372036854775808", "-9223372036854775808"} {
		if n, ok := pyIntOfFloat(arg); ok {
			t.Errorf("pointer delta %s was accepted as %d", arg, n)
		}
	}
	if n, ok := pyIntOfFloat("2.6"); !ok || n != 2 {
		t.Errorf("ordinary fractional delta = %d, %t, want 2, true", n, ok)
	}
}

func TestScreenshotRetriesAnUnansweredCapture(t *testing.T) {
	refused := errors.New("second request was refused")
	calls := 0
	_, err := tvScreenshot(func(uri string) (*py.Object, error) {
		if uri != "ssap://tv/executeOneShot" {
			t.Errorf("screenshot requested %s", uri)
		}
		calls++
		if calls == 1 {
			return nil, errNoAnswer
		}
		return nil, refused
	})
	if calls != 2 || !errors.Is(err, refused) {
		t.Errorf("screenshot made %d requests and returned %v, want two requests and the second error", calls, err)
	}
}
