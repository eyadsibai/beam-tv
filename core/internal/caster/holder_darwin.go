package caster

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// portHolders asks lsof, which macOS has, and ps for the command lines. They're the programs in
// the way of this address, or with none given all that have the port.
func portHolders(address string, port int) (found []holder) {
	r, err := run(context.Background(), 3*time.Second, "", "lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fpn")
	if err != nil {
		return nil
	}
	for _, pid := range lsofPIDs(r.out, address) {
		ps, err := run(context.Background(), 3*time.Second, "", "ps", "-o", "command=", "-p", strconv.Itoa(pid))
		if err != nil {
			continue // it has ended since
		}
		if name := programName(strings.Fields(ps.out)); name != "" {
			found = append(found, holder{name, pid})
		}
	}
	return found
}
