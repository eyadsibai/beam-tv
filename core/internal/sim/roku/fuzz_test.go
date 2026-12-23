//go:build linux || darwin

package roku

import (
	"strings"
	"testing"
)

// The Roku driver is not yet on main. Exercise the current ECP simulator's
// incoming query parser while its reply-parser fuzz target waits for the driver.
func FuzzRokuECPQuery(f *testing.F) {
	f.Add("contentId=fixture%2Fitem&mediaType=movie")
	f.Add("mediaType=movie&mediaType=episode&contentId=a+b")
	f.Add("empty=&missing&x=%00%ff&x=%ZZ")
	f.Add("%E2%82%AC=title%26subtitle")
	f.Add("=\xff%f1") // retained from a fuzz run
	f.Add(strings.Repeat("key=a&", 4096))
	f.Add("")
	f.Fuzz(func(t *testing.T, query string) {
		if len(query) > 64*1024 { // bounded ECP query, no server startup
			return
		}
		params := parseQS(query)
		seen := make(map[string]bool, len(params))
		for _, p := range params {
			if seen[p.Name] || p.Value == "" {
				t.Fatal("ECP parser retained a duplicate or empty value")
			}
			seen[p.Name] = true
		}
	})
}
