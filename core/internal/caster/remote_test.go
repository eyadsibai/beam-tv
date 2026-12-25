package caster

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

func TestRemoteCannotOpenMediaDoor(t *testing.T) {
	t.Setenv(route.Selected, "127.0.0.1")
	s := new(Server)
	if url, release, err := s.Open("127.0.0.1", []string{"127.0.0.1"}); err != route.ErrMedia || url != "" || release != nil {
		if release != nil {
			release()
		}
		t.Fatalf("opened a listener: %s %v", url, err)
	}
}
