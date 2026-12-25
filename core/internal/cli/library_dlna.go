package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/library"
	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

func (b *beam) libraryAddDLNA(ctx context.Context, args []string) error {
	const usage = "usage: rimokon library add dlna DESCRIPTION_URL [--name NAME]"
	if len(args) != 1 && len(args) != 3 {
		return errors.New(usage)
	}
	l := library.Library{Kind: library.DLNAKind, Name: library.DLNAKind}
	if len(args) == 3 {
		if args[1] != "--name" {
			return errors.New(usage)
		}
		l.Name = args[2]
	}
	if !config.IsName(l.Name) {
		return errors.New("a library's name is lowercase letters, digits and _")
	}
	address, err := library.CheckDLNAURL(args[0])
	if err != nil {
		return err
	}
	l.URL = address
	if err := config.LibraryEditable(l.Name); err != nil {
		return err
	}
	unlock, err := library.LockMutation(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	called, err := l.VerifyDLNA(ctx)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	where, previous, cleanup, err := l.SaveDLNAHeld()
	if err != nil {
		return err
	}
	fmt.Fprintf(b.stdout, "added %s as the library %s (saved in %s); try: rimokon library browse --library %s\n", called, l.Name, where, l.Name)
	if cleanup != nil {
		fmt.Fprintf(b.stderr, "%s: %v\n", naming.Command(), cleanup)
	}
	if previous != nil && previous.SignOutIfUnusedHeld(context.WithoutCancel(ctx)) != nil {
		fmt.Fprintln(b.stderr, naming.Command()+": couldn't clean up the previous Jellyfin sign-in; check Dashboard > Devices")
	}
	return nil
}

func (b *beam) libraryDLNABrowse(ctx context.Context, args []string) error {
	const usage = "usage: rimokon library browse --library NAME [--container ID] [--offset N] [--limit N] [--json]"
	want, container := "", "0"
	offset, limit := 0, 50
	asJSON := false
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		if a == "--json" {
			asJSON = true
			continue
		}
		if len(args) == 0 {
			return errors.New(usage)
		}
		value := args[0]
		args = args[1:]
		switch a {
		case "--library":
			want = value
		case "--container":
			container = value
		case "--offset", "--limit":
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || (a == "--limit" && (n == 0 || n > 200)) {
				return errors.New("browse offset must be non-negative and limit must be 1–200")
			}
			if a == "--offset" {
				offset = n
			} else {
				limit = n
			}
		default:
			return errors.New(usage)
		}
	}
	l, err := library.PickFrom(want, library.AllFrom(b.settings))
	if err != nil {
		return err
	}
	page, err := l.DLNABrowse(ctx, container, offset, limit)
	if err != nil {
		return err
	}
	if !asJSON {
		if l.Server == "" {
			fmt.Fprintln(b.stderr, "browse only: use rimokon library add dlna to verify this server before playing")
		}
		b.printRows(page.Rows, false)
		if page.NextOffset != nil {
			fmt.Fprintf(b.stdout, "next page: --offset %d\n", *page.NextOffset)
		}
		return nil
	}
	items := []any{}
	for _, row := range page.Rows {
		items = append(items, row.Object())
	}
	var next any
	if page.NextOffset != nil {
		next = *page.NextOffset
	}
	fmt.Fprintln(b.stdout, py.Dumps(py.NewObject().Set("container", page.Container).Set("items", items).Set("next_offset", next), false))
	return nil
}

func (b *beam) findDLNALibraries(ctx context.Context, args []string) error {
	asJSON := len(args) == 2 && args[1] == "--json"
	if !(asJSON || len(args) == 1) || args[0] != library.DLNAKind {
		return errors.New("usage: rimokon library discover dlna [--json]")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	candidates, err := discover.MediaServers(ctx)
	if err != nil {
		return err
	}
	rows := []any{}
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A numeric LOCATION bound to the sender is required before the first GET.
		// The verified UDN must then agree with the UUID in that same answer.
		probe, stop := context.WithTimeout(ctx, 2*time.Second)
		client, err := dlna.Open(probe, candidate.Location, candidate.UDN)
		stop()
		if err != nil {
			continue
		}
		client.Close()
		title := discover.Clean(client.Name)
		if asJSON {
			rows = append(rows, py.NewObject().Set("name", title).Set("url", candidate.Location).Set("server", client.UDN))
		} else {
			fmt.Fprintf(b.stdout, "%s  %s\n", title, candidate.Location)
		}
	}
	if asJSON {
		fmt.Fprintln(b.stdout, py.Dumps(rows, false))
	}
	return nil
}
