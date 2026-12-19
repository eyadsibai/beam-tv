//go:build linux || darwin

package emulator

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.EmulatorMain(m) }
