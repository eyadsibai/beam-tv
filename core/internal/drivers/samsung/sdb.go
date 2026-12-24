package samsung

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

const sdbPort = "26101"
const sdbMaxList = 2 << 20

// sdbApps reads the installed-app inventory on a TV already connected in Tizen
// Developer Mode. Always select its serial, even when sdb knows only one device.
func sdbApps(ctx context.Context, host string) ([]device.App, error) {
	path, err := exec.LookPath("sdb")
	if err != nil {
		return nil, device.Errorf(device.ErrCantDo, "sdb isn't installed; add Tizen Studio's tools directory to PATH")
	}
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	serial := net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"), sdbPort)
	cmd := exec.CommandContext(wait, path, "-s", serial, "shell", "0", "vd_applist")
	cmd.WaitDelay = time.Second
	var out sdbOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if out.tooLarge {
			return nil, device.Errorf(device.ErrCantDo, fmt.Sprintf("sdb's app list is larger than Rimokon reads (%d MiB)", sdbMaxList>>20))
		}
		return nil, device.Errorf(device.ErrCantDo, "sdb couldn't list apps; check Developer Mode and make sure this TV is connected in sdb")
	}
	list, err := parseSDBApps(out.buf.String())
	if err != nil {
		return nil, device.Errorf(device.ErrCantDo, "sdb didn't return a complete app list; check that the TV supports vd_applist")
	}
	return list, nil
}

type sdbOutput struct {
	buf      bytes.Buffer
	tooLarge bool // it wrote more than sdbMaxList
}

func (b *sdbOutput) Write(p []byte) (int, error) {
	if len(p) > sdbMaxList-b.buf.Len() {
		b.tooLarge = true
		return 0, errors.New("sdb app list is too large")
	}
	return b.buf.Write(p)
}

var sdbAppID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

func parseSDBApps(raw string) ([]device.App, error) {
	count, rows := -1, 0
	var list []device.App
	seen := map[string]bool{}
	var id, tizenID, title string
	flush := func() {
		if !sdbAppID.MatchString(id) {
			id = tizenID
		}
		if sdbAppID.MatchString(id) {
			rows++
			if !seen[id] {
				seen[id] = true
				if title == "" {
					title = id
				}
				list = append(list, device.App{ID: id, Name: title})
			}
		}
		id, tizenID, title = "", "", ""
	}
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if n, ok := strings.CutPrefix(line, "apps count:"); ok {
			if value, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				count = value
			}
			continue
		}
		if !strings.HasPrefix(line, "--------------") {
			continue
		}
		field := strings.TrimLeft(line, "-")
		if field == "" {
			flush()
			continue
		}
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		value = strings.TrimSuffix(value, "-------------")
		switch strings.TrimSpace(key) {
		case "app_id":
			id = strings.TrimSpace(value)
		case "app_tizen_id":
			tizenID = strings.TrimSpace(value)
		case "app_title":
			title = discover.Clean(value)
		}
	}
	flush()
	if count != rows {
		return nil, errors.New("sdb app count doesn't match its rows")
	}
	sort.SliceStable(list, func(i, j int) bool { return textfmt.Lower(list[i].Name) < textfmt.Lower(list[j].Name) })
	return list, nil
}
