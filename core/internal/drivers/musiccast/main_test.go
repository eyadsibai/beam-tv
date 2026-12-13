package musiccast

import (
	"os"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil/speakertest"
)

func TestMain(m *testing.M) { os.Exit(speakertest.Main(m, &dial)) }
