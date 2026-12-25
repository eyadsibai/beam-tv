package musiccast

import (
	"os"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker/speakertest"
)

func TestMain(m *testing.M) { os.Exit(speakertest.Main(m, &dial)) }
