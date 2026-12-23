package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

const alertUsage = "usage: beam alert [--title TITLE] [--for DURATION] [--stdin | MESSAGE]"

type alertOptions struct {
	title, message string
	duration       time.Duration
	stdin          bool
}

func alertForm(words []string) ([]string, bool) {
	if len(words) > 0 && words[0] == "tv" {
		words = words[1:]
	}
	if len(words) > 0 && words[0] == "alert" {
		return words[1:], true
	}
	return nil, false
}

func parseAlert(args []string) (alertOptions, error) {
	var a alertOptions
	for len(args) > 0 {
		switch args[0] {
		case "--title":
			if len(args) < 2 || a.title != "" {
				return a, errors.New(alertUsage)
			}
			a.title = args[1]
			if err := validAlertText(a.title); err != nil {
				return a, err
			}
			args = args[2:]
		case "--for":
			if len(args) < 2 || a.duration != 0 {
				return a, errors.New(alertUsage)
			}
			d, err := time.ParseDuration(args[1])
			if err != nil || d <= 0 {
				return a, errors.New("alert duration must be positive (for example 30s)")
			}
			a.duration = d
			args = args[2:]
		case "--stdin":
			if a.stdin {
				return a, errors.New(alertUsage)
			}
			a.stdin = true
			args = args[1:]
		default:
			if args[0] == "--" {
				args = args[1:]
			} else if strings.HasPrefix(args[0], "-") || slices.Contains(args, "--stdin") {
				return a, errors.New(alertUsage)
			}
			if a.stdin || len(args) == 0 {
				return a, errors.New(alertUsage)
			}
			a.message = strings.Join(args, " ")
			args = nil
		}
	}
	if !a.stdin {
		if err := validAlertText(a.message); err != nil {
			return a, err
		}
	}
	return a, nil
}

func validAlertText(s string) error {
	if !textfmt.IsNotificationLine(s) {
		return errors.New("alert text must be one non-blank line of printable UTF-8 text")
	}
	if utf8.RuneCountInString(s) > notifyMaxRunes {
		return errors.New("alert text must be at most 160 characters")
	}
	return nil
}

func alertMessage(a alertOptions, stdin io.Reader) (string, error) {
	if a.stdin {
		return notificationText([]string{"--stdin"}, stdin)
	}
	return a.message, nil
}

func alertLabel(msg string) string {
	if strings.ContainsFunc(msg, func(r rune) bool { return unicode.Is(unicode.Arabic, r) }) {
		return "موافق"
	}
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if locale := os.Getenv(name); locale != "" {
			language, _, _ := strings.Cut(strings.ToLower(locale), "_")
			language, _, _ = strings.Cut(language, ".")
			if language == "ar" {
				return "موافق"
			}
			break
		}
	}
	return "OK"
}

// The alert route requires a saved TV and never resolves an address by discovery.
// A private stdin alert requires an explicit exact name before reading input.
func (b *beam) alert(ctx context.Context, args []string, snapshot config.DispatchSettings) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(b.stdout, helpDetails("alert"))
		return 0
	}
	a, err := parseAlert(args)
	if err != nil {
		fmt.Fprintln(b.stderr, "beam: "+err.Error())
		return 1
	}
	s := snapshot.Values
	names, tvs := config.TVs(s)
	selector := b.wantTV
	if b.explicitTVSet {
		selector = b.explicitTV
	} else if selector == "" {
		selector = s.Value("BEAM_TV")
	}
	var tv *config.Dict
	if b.explicitTVSet || selector != "" {
		tv = tvs[strings.TrimPrefix(selector, "=")]
	} else if len(names) != 0 {
		tv = tvs[names[0]]
	}
	if a.stdin && (!b.explicitTVSet || tv == nil) {
		fmt.Fprintln(b.stderr, "beam: alert --stdin needs an explicit, exact TV name (-t NAME)")
		return 2
	}
	if tv == nil {
		fmt.Fprintln(b.stderr, "beam: alert needs an exact configured TV; run beam tvs or beam setup")
		return 2
	}
	if kind := tv.Value("kind"); kind != "lg" {
		fmt.Fprintf(b.stderr, "beam: the %s (%s) can't show an alert; use the full-screen message command when available\n", tv.Value("name"), kind)
		return 2
	}
	msg, err := alertMessage(a, os.Stdin)
	if err != nil {
		fmt.Fprintln(b.stderr, "beam: "+err.Error())
		return 1
	}
	b.exportSnapshot(snapshot.Environment, tv)
	cfg := device.Config{Name: tv.Value("name"), Kind: "lg", Host: tv.Value("host"), Fields: map[string]string{}}
	for _, key := range tv.Keys() {
		cfg.Fields[key] = tv.Value(key)
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return b.failed(err)
	}
	alert, ok := drv.(device.Alerter)
	if !ok {
		return b.die("this TV can't show an alert")
	}
	c := &command{beam: b, drv: drv, tv: cfg.Name, kind: cfg.Kind}
	return b.stoppably(ctx, func(ctx context.Context) int {
		if err := alert.Alert(ctx, a.title, msg, alertLabel(msg), a.duration); err != nil {
			c.logErr = "alert failed"
			return c.gone("alert", err)
		}
		return 0
	})
}
