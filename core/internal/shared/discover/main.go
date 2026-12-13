package discover

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
)

// CastMain prints the Google Cast devices on the network, as discover.py's mdns_sweep has
// them: {address: {id, name, model, video}}. Nothing runs it but the tests
// (tests/contract/test_cast_search.py), until beam discover is in Go (#103, part A3) and
// takes its place.
func CastMain(_ []string, stdout, stderr io.Writer) int {
	type device struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Model string `json:"model"`
		Video bool   `json:"video"`
	}
	nets, err := Networks()
	var answers []Answer
	if err == nil {
		answers, _, err = Browse(context.Background(), nets, CastService)
	}
	if err != nil {
		fmt.Fprintln(stderr, "beam-core: couldn't search the network:", err)
		return 1
	}
	found := map[string]device{}
	for ip, c := range Casts(answers) {
		found[ip.String()] = device(c)
	}
	if err := json.NewEncoder(stdout).Encode(found); err != nil {
		return 1
	}
	return 0
}
