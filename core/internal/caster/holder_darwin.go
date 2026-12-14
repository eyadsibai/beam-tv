package caster

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// portHolder asks lsof, which macOS has, and ps for the command line. It's of a program in the
// way of this address, or with none given of any.
func portHolder(address string, port int) holder {
	r, err := run(context.Background(), 3*time.Second, "", "lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fpn")
	if err != nil {
		return holder{}
	}
	for _, pid := range lsofPIDs(r.out, address) {
		ps, err := run(context.Background(), 3*time.Second, "", "ps", "-o", "command=", "-p", strconv.Itoa(pid))
		if err != nil {
			return holder{}
		}
		if name := programName(strings.Fields(ps.out)); name != "" {
			return holder{name, pid}
		}
	}
	return holder{}
}
