package doctor

// What's known of a kind of TV comes from its driver; the program links them all through cli.
import (
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/androidtv"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/cec"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/chromecast"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/dlnatv"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/lg"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/musiccast"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/roku"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/samsung"
)
