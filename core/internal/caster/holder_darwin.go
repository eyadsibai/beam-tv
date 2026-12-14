package caster

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// portHolder asks lsof, which macOS has, and ps for the command line.
func portHolder(port int) holder {
	r, err := run(context.Background(), 3*time.Second, "", "lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fp")
	if err != nil {
		return holder{}
	}
	for _, line := range strings.Split(r.out, "\n") {
		pid, err := strconv.Atoi(strings.TrimPrefix(line, "p"))
		if err != nil || !strings.HasPrefix(line, "p") {
			continue
		}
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
