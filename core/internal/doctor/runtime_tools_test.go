package doctor

import (
	"context"
	"strings"
	"testing"
)

func TestNoLegacyRuntimeTools(t *testing.T) {
	l := newLab(t, "")
	delete(l.tools, "python3")
	delete(l.tools, "uv")
	delete(l.tools, "jq")
	r := l.Run(context.Background())
	for _, c := range r.Checks {
		if c.Group == "tools" && (strings.HasPrefix(c.Title, "python") || c.Title == "uv" || c.Title == "jq" || c.Title == "beam-core") {
			t.Errorf("legacy runtime check: %+v", c)
		}
	}
	for _, cmd := range l.ran {
		if strings.HasPrefix(cmd, "python") || strings.HasPrefix(cmd, "uv ") || strings.HasPrefix(cmd, "jq ") || strings.HasPrefix(cmd, "beam-core ") {
			t.Errorf("doctor ran a legacy runtime tool: %q", cmd)
		}
	}
}
