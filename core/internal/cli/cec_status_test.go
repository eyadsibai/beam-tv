package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestAggregateStatusOnlyCECAdapterBusyFails(t *testing.T) {
	sandbox(t, "")
	for _, tc := range []struct {
		kind string
		err  error
		code int
		want string
	}{
		{"cec", device.ErrBusy, 1, "cectv: fixture failure\n"},
		{"cec", device.ErrNoAnswer, 0, "cectv: fixture failure\n"},
		{"cec", device.ErrUnreachable, 0, "cectv: fixture failure\n"},
		{"lg", device.ErrBusy, 0, "lgtv: status failed: fixture failure\n"},
		{"lg", device.ErrNoAnswer, 0, "lgtv: status failed: fixture failure\n"},
		{"samsung", device.ErrBusy, 0, "samsungtv: fixture failure\n"},
		{"chromecast", device.ErrNoAnswer, 0, "chromecast: fixture failure\n"},
		{"dlna", device.ErrNoAnswer, 0, ""},
	} {
		t.Run(tc.kind+"/"+tc.err.Error(), func(t *testing.T) {
			var out, stderr bytes.Buffer
			c := &command{
				beam: &beam{stdout: &out, stderr: &stderr},
				kind: tc.kind,
				drv:  fakeDriver{s: samsungTV{err: device.Errorf(tc.err, "fixture failure")}},
			}
			code := c.status(context.Background())
			if code != tc.code || out.Len() != 0 || stderr.String() != tc.want {
				t.Fatalf("status = %d, stdout %q, stderr %q; want %d, %q",
					code, out.String(), stderr.String(), tc.code, tc.want)
			}
		})
	}
}
