package ci

import (
	"errors"
	"go/build"
	"testing"
)

func TestAndroidEmulatorHelperExcludedFromDefaultBuilds(t *testing.T) {
	// Nix's buildGoModule discovers main packages with the default Go build
	// context. The launcher builds this explicit source file only as needed.
	ctx := build.Default
	ctx.BuildTags = nil
	_, err := ctx.ImportDir("../../cmd/atv-emulator-helper", 0)
	var noGo *build.NoGoError
	if !errors.As(err, &noGo) {
		t.Fatalf("default Go build can discover the development helper: %v", err)
	}
}
