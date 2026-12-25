package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/commandlist"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/library"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// beam library: media servers set up, searched and forgotten, as library.py did it but for
// what docs/go-redesign.md lists; internal/contract/library holds Beam to that behavior.

const libraryHelp = `= add: set up a Jellyfin or Plex server | zsh: set up a Jellyfin, Plex or DLNA server
  rimokon library add jellyfin URL [--name NAME] [--user USER] [--api-key]
                                 sign in once (the password is asked without echo and never
                                 saved), or paste an API key; Rimokon keeps only the token
  rimokon library add plex URL [--name NAME]
                                 paste a Plex token (asked without echo)
= discover: look for DLNA media servers | zsh: look for media servers
  rimokon library discover dlna [--json]
                                 ask for local media servers without saving any
  rimokon library add dlna DESCRIPTION_URL [--name NAME]
                                 register a read-only media server
= browse: browse a DLNA folder | zsh: open a DLNA folder
  rimokon library browse --library NAME [--container ID] [--offset N] [--limit N] [--json]
                                 browse media server folders
= list: the libraries set up
  rimokon library list [--json]  the libraries set up
= remove: forget a library
  rimokon library remove NAME    forget one, and its token
= search: find movies and episodes
  rimokon library search [--json] [--library NAME] [--limit N] [--] QUERY | --stdin
= recent: what was added last
  rimokon library recent [--json] [--library NAME] [--limit N]
                                 videos to cast: movies and episodes (a matching show brings
                                 its episodes), newest first for recent; after --, the
                                 query is all words, even ones that start with -
`

func (b *beam) library(args []string) int {
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	ctx := context.Background()
	var err error
	switch cmd {
	case "discover", "add", "remove", "forget", "list", "search", "recent", "browse":
		if err := b.librarySettings(); err != nil {
			return b.failed(err)
		}
	}
	switch cmd {
	case "", "-h", "--help", "help":
		fmt.Fprint(b.stdout, commandlist.Text(libraryHelp))
	case "add":
		err = b.untilStopped(ctx, func(ctx context.Context) error { return b.libraryAdd(ctx, args) })
	case "list":
		err = b.libraryList(args)
	case "remove", "forget":
		err = b.untilStopped(ctx, func(ctx context.Context) error { return b.libraryRemove(ctx, args) })
	case "search", "recent":
		err = b.libraryBrowse(ctx, cmd, args)
	case "discover":
		err = b.untilStopped(ctx, func(ctx context.Context) error { return b.findDLNALibraries(ctx, args) })
	case "browse":
		err = b.untilStopped(ctx, func(ctx context.Context) error { return b.libraryDLNABrowse(ctx, args) })
	default:
		err = fmt.Errorf("unknown command %s (rimokon library --help)", py.Repr(cmd))
	}
	var code stopped
	if errors.As(err, &code) {
		return int(code)
	}
	if err != nil {
		if text := err.Error(); text != "" {
			fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), text)
		}
		b.logErr = cmp.Or(b.logErr, library.LogText(err))
		return 1
	}
	return 0
}

// untilStopped is do, or a signal: then beam ends by it, once what's asked of a server is dropped
// and the terminal is as it was. The signals after the first wait for that, as for
// untilSignalWithCleanUp (for cleanUpGrace at most): a question for a secret doesn't show
// what's typed (#418).
func (b *beam) untilStopped(ctx context.Context, do func(context.Context) error) (err error) {
	code := b.stoppablyThen(ctx, holdForCleanUp, func(ctx context.Context) int {
		if err = do(ctx); errors.Is(err, errCancelled) && ctx.Err() != nil {
			fmt.Fprintf(b.stderr, "%s: %v\n", naming.Command(), err)
		}
		return 0
	})
	if code != 0 {
		return stopped(code)
	}
	return err
}

// librarySettings readies the settings before anything else is read: a proxy or a certificate's
// file set there counts, as when the bash beam ran the config.
func (b *beam) librarySettings() error {
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return err
	}
	b.settings = snapshot.Values
	b.exportSnapshot(snapshot.Environment, nil)
	return nil
}

// ---------- asking ----------

var errCancelled = errors.New("cancelled")

// answer reads an answer: typed, for a prompt, or a line of stdin when that isn't a terminal. A
// secret one isn't shown as it's typed. Only the line's end is taken off it.
func (b *beam) answer(ctx context.Context, prompt string, secret bool) (string, error) {
	fd := os.Stdin.Fd()
	before, err := term.Get(fd)
	if err != nil {
		line, _ := readLine(ctx, os.Stdin)
		return line, ctx.Err()
	}
	to := b.stderr
	if _, err := term.Get(os.Stderr.Fd()); err != nil { // the question must be seen: rimokon library add ... 2>log
		if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
			defer tty.Close()
			to = tty
		}
	}
	if secret {
		// Ctrl-\ would end beam at once, and leave the terminal so: it asks beam to stop, as Ctrl-C does
		quit := make(chan os.Signal, 1)
		notify(quit, syscall.SIGQUIT)
		defer signal.Stop(quit)
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		var quits atomic.Bool
		go func() {
			select {
			case <-quit:
				quits.Store(true)
				stop()
			case <-ctx.Done():
			}
		}()
		defer func() {
			if quits.Load() {
				b.endBy = syscall.SIGQUIT
			}
		}()
		quiet := *before
		quiet.Lflag &^= syscall.ECHO
		if err := term.Set(fd, &quiet); err != nil {
			return "", fmt.Errorf("can't hide what's typed on this terminal (%w)", err)
		}
		defer func() {
			term.Set(fd, before)
			fmt.Fprintln(to) // the Enter that wasn't shown
		}()
	}
	fmt.Fprint(to, prompt)
	line, err := readLine(ctx, os.Stdin)
	if ctx.Err() != nil || err != nil && line == "" {
		return "", errCancelled
	}
	return line, nil
}

// readLine reads up to the end of a line and not a byte more, as the next question has the rest;
// or until ctx is done.
func readLine(ctx context.Context, from io.Reader) (string, error) {
	in, release := term.Interruptible(from)
	defer context.AfterFunc(ctx, release)()
	defer release()
	var line []byte
	one := make([]byte, 1)
	for len(line) < py.StdinLineMax {
		n, err := in.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			line = append(line, one[0])
		}
		if err != nil {
			return strings.TrimRight(string(line), "\r"), err
		}
	}
	return strings.TrimRight(string(line), "\r"), nil
}

// ---------- the commands ----------

// unknownOption names an option library doesn't have.
func unknownOption(o string) error {
	return fmt.Errorf("unknown option %s (rimokon library --help)", py.Repr(o))
}

func (b *beam) libraryAdd(ctx context.Context, args []string) (err error) {
	if len(args) > 0 && args[0] == library.DLNAKind {
		return b.libraryAddDLNA(ctx, args[1:])
	}
	if len(args) < 2 || !slices.Contains(library.Kinds, args[0]) {
		return errors.New("usage: rimokon library add jellyfin|plex URL [--name NAME] [--user USER] [--api-key]")
	}
	l := library.Library{Kind: args[0], Name: args[0]}
	if l.URL, err = library.CheckURL(args[1]); err != nil {
		return err
	}
	user, apiKey := "", false
	for rest := args[2:]; len(rest) > 0; rest = rest[1:] {
		switch {
		case rest[0] == "--name" && len(rest) > 1:
			l.Name, rest = rest[1], rest[1:]
		case rest[0] == "--user" && len(rest) > 1:
			user, rest = rest[1], rest[1:]
		case rest[0] == "--api-key" && l.Kind == "jellyfin":
			apiKey = true
		default:
			return unknownOption(rest[0])
		}
	}
	if !config.IsName(l.Name) {
		return fmt.Errorf("a library's name is lowercase letters, digits and _, not %s", py.Repr(l.Name))
	}
	if err := config.LibraryEditable(l.Name); err != nil { // before asking for anything
		return err
	}
	var s *library.Server
	switch {
	case l.Kind == "plex":
		fmt.Fprintln(b.stderr, "Plex token (Plex Web: a video's ... menu, Get Info, View XML; the X-Plex-Token= part of the address).")
		s, err = b.withToken(ctx, l, "Plex token: ", "no token given")
		user = ""
	case apiKey:
		fmt.Fprintln(b.stderr, "A Jellyfin API key (Dashboard, API Keys, +).")
		s, err = b.withToken(ctx, l, "API key: ", "no API key given")
	default:
		s, err = b.signIn(ctx, l, user)
		user = ""
	}
	session := l.Kind == "jellyfin" && !apiKey
	if err != nil && (!session || s == nil) {
		return err
	}
	// Questions and password sign-in are outside the lock. Check a pasted token inside
	// it, so an earlier library operation cannot revoke it between validation and saving.
	// Even a failed check may have a password session to clean up.
	cleanupWarning := naming.Command() + ": couldn't clean up the Jellyfin sign-in; check Dashboard > Devices"
	lockCtx := ctx
	if session && s != nil {
		lockCtx = context.WithoutCancel(ctx)
	}
	unlock, lockErr := library.LockMutation(lockCtx)
	if lockErr != nil {
		if session && s != nil {
			fmt.Fprintln(b.stderr, cleanupWarning)
		}
		if err != nil {
			return err
		}
		return lockErr
	}
	defer unlock()
	if session && s != nil {
		defer func() {
			if err != nil && s.SignOutIfUnusedHeld(context.WithoutCancel(ctx)) != nil {
				fmt.Fprintln(b.stderr, cleanupWarning)
			}
		}()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return err
	}
	called, err := s.Check(ctx, user)
	if err == nil { // past here it's set up, whole, and then beam stops
		err = ctx.Err()
	}
	if err != nil {
		return err
	}
	where, previous, err := s.SaveHeld(session)
	if err != nil {
		return err
	}
	fmt.Fprintf(b.stdout, "added %s as the library %s (saved in %s); try: rimokon library recent\n", called, l.Name, where)
	if previous != nil && previous.SignOutIfUnusedHeld(context.WithoutCancel(ctx)) != nil {
		fmt.Fprintln(b.stderr, naming.Command()+": couldn't clean up the previous Jellyfin sign-in; check Dashboard > Devices")
	}
	return nil
}

func (b *beam) withToken(ctx context.Context, l library.Library, prompt, none string) (*library.Server, error) {
	token, err := b.answer(ctx, prompt, true)
	if err != nil {
		return nil, err
	}
	if token = py.Strip(token); token == "" { // a paste brings spaces
		return nil, errors.New(none)
	}
	return l.With(token), nil
}

func (b *beam) signIn(ctx context.Context, l library.Library, user string) (*library.Server, error) {
	if user == "" {
		said, err := b.answer(ctx, "Jellyfin user: ", false)
		if err != nil {
			return nil, err
		}
		if user = py.Strip(said); user == "" {
			return nil, errors.New("no user given")
		}
	}
	password, err := b.answer(ctx, "Password for "+user+": ", true) // sent as typed, its spaces too
	if err != nil {
		return nil, err
	}
	return l.SignIn(ctx, user, password)
}

func (b *beam) libraryList(args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return errors.New("usage: rimokon library list [--json]")
	}
	libs := library.AllFrom(b.settings)
	if asJSON {
		rows := []any{}
		for _, l := range libs {
			row := py.NewObject().Set("name", l.Name).Set("kind", l.Kind).Set("url", l.URL).Set("signed_in", l.Token() != "")
			if l.Kind == library.DLNAKind {
				row.Set("verified", l.Server != "").Set("authentication_required", false)
			}
			rows = append(rows, row)
		}
		fmt.Fprintln(b.stdout, py.Dumps(rows, true))
		return nil
	}
	if len(libs) == 0 {
		fmt.Fprintln(b.stdout, "no library set up; add one: rimokon library add jellyfin|plex URL")
	}
	for _, l := range libs {
		note := ""
		if l.Kind != library.DLNAKind && l.Token() == "" {
			note = "  (no token: add it again)"
		}
		fmt.Fprintf(b.stdout, "  %-14s %-9s %s%s\n", l.Name, l.Kind, l.URL, note)
	}
	return nil
}

func (b *beam) libraryRemove(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: rimokon library remove NAME")
	}
	unlock, err := library.LockMutation(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	l, err := library.Pick(args[0])
	if err != nil {
		return err
	}
	if err := config.LibraryEditable(l.Name); err != nil {
		return err
	}
	// A password sign-in made this token: the session ends on the server too, once the token is
	// forgotten here. Never an API key's: that's the user's, and other apps may use it
	s, left := l.PasswordSession() // why the session can't be ended, if it has one
	if err := l.ForgetHeld(); err != nil {
		return err
	}
	fmt.Fprintf(b.stdout, "removed the library %s\n", l.Name)
	if s != nil {
		left = s.SignOutIfUnusedHeld(ctx)
	}
	if left != nil {
		fmt.Fprintf(b.stderr, "%s: couldn't sign Rimokon out of %s (%v); its session, called Beam there, stays until you end it there: "+
			"Dashboard > Devices\n", naming.Command(), l.URL, left)
	}
	return nil
}

func (b *beam) libraryBrowse(ctx context.Context, cmd string, args []string) error {
	var words []string
	asJSON, fromStdin, want, limit := false, false, "", 50
	for ; len(args) > 0; args = args[1:] {
		a := args[0]
		if a == "--" { // the rest is the query, even words that start with -
			words = append(words, args[1:]...)
			break
		}
		switch {
		case a == "--json":
			asJSON = true
		case a == "--stdin" && cmd == "search": // kept out of the process list
			fromStdin = true
		case a == "--library" && len(args) > 1:
			want, args = args[1], args[1:]
		case a == "--limit" && len(args) > 1:
			n, ok := py.Int(args[1])
			if !ok {
				return errors.New("--limit takes a number")
			}
			limit, args = 200, args[1:]
			if n.IsInt64() || n.Sign() < 0 {
				limit = int(max(1, min(200, n.Int64())))
			}
			if n.Sign() < 0 {
				limit = 1
			}
		case strings.HasPrefix(a, "--"):
			return unknownOption(a)
		default:
			words = append(words, a)
		}
	}
	usage := errors.New("usage: rimokon library search [--json] [--library NAME] [--] QUERY | --stdin")
	if fromStdin {
		if len(words) > 0 {
			return usage
		}
		line, err := py.StdinLine(os.Stdin, false)
		if err != nil {
			return err
		}
		words = []string{line}
	}
	query := py.Strip(strings.Join(words, " "))
	if cmd == "search" && query == "" {
		return usage
	}
	libs := library.AllFrom(b.settings)
	if want != "" || len(libs) <= 1 {
		l, err := library.PickFrom(want, libs) // it says when there's none
		if err != nil {
			return err
		}
		libs = []library.Library{l}
	}
	return b.untilStopped(ctx, func(ctx context.Context) error { return b.libraryRows(ctx, cmd, libs, query, limit, asJSON) })
}

// libraryRows prints what the libraries have, each asked in its turn: one that can't be asked
// doesn't keep the others' rows back.
func (b *beam) libraryRows(ctx context.Context, cmd string, libs []library.Library, query string, limit int, asJSON bool) error {
	var rows []library.Row
	var failed error
	for _, l := range libs {
		found, err := browse(ctx, l, cmd, query, limit)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			fmt.Fprintf(b.stderr, "%s: %s: %v\n", naming.Command(), l.Name, err)
			failed = err
			continue
		}
		rows = append(rows, found...)
	}
	if failed != nil {
		b.logErr = library.LogText(failed)
		if len(rows) == 0 {
			return errors.New("") // said above
		}
	}
	if cmd == "recent" && len(libs) > 1 { // newest first across the libraries too
		slices.SortStableFunc(rows, func(x, y library.Row) int { return cmp.Compare(y.Added(), x.Added()) })
		rows = rows[:min(limit, len(rows))]
	}
	b.printRows(rows, asJSON)
	return nil
}

func browse(ctx context.Context, l library.Library, cmd, query string, limit int) ([]library.Row, error) {
	if l.Kind == library.DLNAKind {
		if cmd == "search" {
			return l.SearchDLNA(ctx, query, limit)
		}
		return nil, &library.Error{Msg: "DLNA has no recent date; use rimokon library browse --library " + l.Name, ForLog: "DLNA has no recent date"}
	}
	s, err := l.Open()
	if err != nil {
		return nil, err
	}
	var rows []library.Row
	if cmd == "search" {
		rows, err = s.Search(ctx, query, limit)
	} else {
		rows, err = s.Recent(ctx, limit)
	}
	if err != nil {
		return nil, err
	}
	s.Thumbs(ctx, rows)
	return rows, nil
}

func (b *beam) printRows(rows []library.Row, asJSON bool) {
	if asJSON {
		all := []any{}
		for _, r := range rows {
			all = append(all, r.Object())
		}
		fmt.Fprintln(b.stdout, py.Dumps(all, false))
		return
	}
	if len(rows) == 0 {
		fmt.Fprintln(b.stdout, "nothing found")
	}
	for _, r := range rows {
		length := ""
		if r.Seconds() > 0 {
			length = fmt.Sprintf("  (%d min)", r.Seconds()/60)
		}
		if r.Container() {
			fmt.Fprintf(b.stdout, "%-24s %s/  (folder)\n", r.ID(), r.Label())
			continue
		}
		fmt.Fprintf(b.stdout, "%-24s %s%s\n", r.ID(), r.Label(), length)
	}
}
