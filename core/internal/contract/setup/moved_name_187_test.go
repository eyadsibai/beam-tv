//go:build linux || darwin

package setup

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// Another TV than the current one moved: its new address goes in its own table (#187), however it
// was named, and the current TV's stays as it was.
func TestRelocation187SavesTheNamedTVsAddress(t *testing.T) {
	const (
		old = "192.0.2.11"
		den = "[tv.den]\nkind = 'lg'\nhost = '192.0.2.12'\nmac = 'aa:bb:cc:dd:ee:ff'\n"
		bed = "[tv.bedroom]\nkind = 'lg'\nhost = '" + old + "'\nmac = '" + lg.DefaultMAC + "'\n"
	)
	for name, tc := range map[string]struct {
		env   []string
		words []string
	}{
		"-t":           {nil, []string{"-t", "bedroom", "vol", "30"}},
		"-t, short":    {nil, []string{"-t", "bed", "vol", "30"}},
		"-t, exact":    {nil, []string{"-t", "=bedroom", "vol", "30"}},
		"tv":           {nil, []string{"-t", "bedroom", "tv", "vol", "30"}},
		"notify":       {nil, []string{"-t", "bedroom", "notify", "hi"}},
		"status":       {nil, []string{"-t", "bedroom", "status"}},
		"apps":         {nil, []string{"-t", "bedroom", "apps", "--refresh"}},
		"environment":  {[]string{"BEAM_TV=bedroom"}, []string{"vol", "30"}},
		"both named":   {[]string{"BEAM_TV=den"}, []string{"-t", "bedroom", "vol", "30"}},
		"both, screen": {[]string{"BEAM_TV=den"}, []string{"-t", "bedroom", "key", "HOME"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHome(t)
			h.write("default = 'den'\n" + den + bed)
			h.Stub("ip", `case "$3" in `+lgIP+`) echo "$3 dev lan0 lladdr `+lg.DefaultMAC+` REACHABLE";; esac`)
			h.Stub("avahi-resolve", `printf '%s\t`+lgIP+`\n' "$3"`)
			// notify never pairs, so it's paired first, with the settings put back after it
			h.Stub("moved", `beam=$1 conf=$2; shift 2
cp "$conf" "$conf.was" && "$beam" -t bedroom vol 20 2>/dev/null && mv "$conf.was" "$conf" && exec "$beam" "$@"`)
			r := h.lab.Run(h.With(append(tc.env, "BEAM_NO_DISCOVERY=")...), []contract.Device{tv("lg", lgIP)},
				append([]string{"moved", h.Path("install/bin/rimokon"), h.Path(config)}, tc.words...)...)
			if r.Code != 0 {
				t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
			}
			if conf := h.conf(); !strings.Contains(conf, den) || !strings.Contains(conf, strings.Replace(bed, old, lgIP, 1)) {
				t.Errorf("saved:\n%s", conf)
			}
		})
	}
}
