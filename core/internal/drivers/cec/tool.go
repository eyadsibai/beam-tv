package cec

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// cectv's own commands (device.ToolCommander): find [--json] lists the adapters on this
// computer, as beam adapters (which needs no TV set up) and beam tv find; beam tv host says
// which one the TV's set to use.

// ToolCommand runs find or host, as cectv ran them.
func (d *Driver) ToolCommand(ctx context.Context, verb string, args []string, out io.Writer) error {
	if err := d.Supported(); err != nil {
		return err
	}
	switch verb {
	case "host":
		a, err := d.adapter()
		if err != nil {
			return err
		}
		fmt.Fprintln(out, a)
		return nil
	case "find":
		return d.find(ctx, args, out)
	}
	return device.Errorf(device.ErrCantDo, "unknown command "+textfmt.Repr(verb)+"; see: rimokon tv --help")
}

// find lists the adapters cec-client finds (cec-client -l, with the adapter held, as no
// other command may use it meanwhile): a line each, its port and type, or JSON.
func (d *Driver) find(ctx context.Context, args []string, out io.Writer) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return device.Errorf(device.ErrCantDo, "usage: rimokon tv find [--json]")
	}
	unlock, err := lock(ctx, d.waits)
	if err != nil {
		return err
	}
	defer unlock()
	path, err := cecClientPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(path, "-l")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout // its stderr is let go, as cectv's capture did
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = orphanSignal(&syscall.SysProcAttr{})
	if err := cmd.Start(); err != nil {
		return device.Wrap(device.ErrCantDo, execError(err), err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(d.waits.list.dur())
	defer timer.Stop()
	select {
	case <-done: // its exit status isn't looked at: what it listed is
	case <-ctx.Done():
		cmd.Process.Signal(syscall.SIGINT)
		select {
		case <-done:
		case <-time.After(d.waits.stop.dur()):
			cmd.Process.Kill()
			<-done
		}
		return ctx.Err()
	case <-timer.C:
		cmd.Process.Kill()
		<-done
		return device.Errorf(device.ErrNoAnswer, fmt.Sprintf("cec-client -l didn't finish within %ss", d.waits.list))
	}
	if !utf8.Valid(stdout.Bytes()) { // cectv read it as UTF-8 text, and failed
		return device.Errorf(device.ErrNoAnswer, "cec-client -l said something that isn't UTF-8")
	}
	found := parseAdapters(universal(stdout.String()))
	if asJSON {
		list := make([]any, len(found))
		for i, a := range found {
			list[i] = a
		}
		fmt.Fprintln(out, jsonv.Dumps(list, true))
		return nil
	}
	if len(found) == 0 {
		fmt.Fprintln(out, "no HDMI-CEC adapter found (rimokon adapters lists /dev/cec* and USB-CEC adapters)")
		return nil
	}
	for _, a := range found {
		port, _ := a.Get("com_port").(string)
		kind, _ := a.Get("type").(string)
		fmt.Fprintln(out, textfmt.RStrip(ljust(port, 16)+" "+kind))
	}
	return nil
}

// adapterFields are the "key: value" lines of an adapter's block in cec-client -l that
// find reports, as their JSON keys.
var adapterFields = map[string]string{"com port": "com_port", "vendor id": "vendor_id", "product id": "product_id",
	"firmware version": "firmware_version", "type": "type"}

// parseAdapters is the adapters in `cec-client -l` (libcec's ListDevices): a block of
// "key: value" lines each, starting with "device:", the fields in the order they came.
// Only those with a com port (what cec-client takes as its port) that could be one.
func parseAdapters(text string) []*jsonv.Object {
	var found []*jsonv.Object
	var cur *jsonv.Object
	for _, line := range textfmt.SplitLines(text) {
		k, v, sep := cutColon(line)
		if !sep {
			continue
		}
		k, v = textfmt.Strip(k), textfmt.Strip(v)
		if k == "device" {
			cur = jsonv.NewObject()
			found = append(found, cur)
		} else if key, ok := adapterFields[k]; ok && cur != nil {
			cur.Set(key, v)
		}
	}
	var out []*jsonv.Object
	for _, a := range found {
		if port, _ := a.Get("com_port").(string); port != "" && adapterRE.MatchString(port) {
			out = append(out, a)
		}
	}
	return out
}

// cutColon is str.partition(":").
func cutColon(s string) (before, after string, found bool) {
	if i := strings.IndexByte(s, ':'); i >= 0 {
		return s[:i], s[i+1:], true
	}
	return s, "", false
}

// ljust is str.ljust(n): padded with spaces to n characters.
func ljust(s string, n int) string {
	for c := utf8.RuneCountInString(s); c < n; c++ {
		s += " "
	}
	return s
}
