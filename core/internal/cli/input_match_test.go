package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

type listedInputTV struct {
	bareTV
	inputs []device.Input
	picked []device.Input
}

func (s *listedInputTV) Inputs(context.Context) ([]device.Input, error) {
	return s.inputs, nil
}

func (s *listedInputTV) SetInput(_ context.Context, input device.Input) error {
	s.picked = append(s.picked, input)
	return nil
}

func TestInputPrefersExactID(t *testing.T) {
	inputs := []device.Input{
		{ID: "AV1", Label: "AV1 (HDMI_1 adapter)"},
		{ID: "HDMI_1", Label: "Game Console"},
		{ID: "HDMI_2", Label: "Game Console 2"},
	}
	for _, tc := range []struct{ query, id, label string }{
		{"1", "HDMI_1", "Game Console"},
		{"hdmi_1", "HDMI_1", "Game Console"},
		{"game console", "HDMI_1", "Game Console"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			tv := &listedInputTV{inputs: inputs}
			var out, errOut bytes.Buffer
			c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "lg", drv: fakeDriver{s: tv}}
			code := c.input(context.Background(), []string{tc.query})
			if code != 0 || errOut.Len() != 0 || out.String() != "switched to "+tc.id+" ("+tc.label+")\n" ||
				len(tv.picked) != 1 || tv.picked[0].ID != tc.id {
				t.Fatalf("input %q: exit %d, stdout %q, stderr %q, selected %v", tc.query, code, out.String(), errOut.String(), tv.picked)
			}
		})
	}
}
