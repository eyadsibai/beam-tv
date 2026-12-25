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

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

const alertUsage = "usage: rimokon alert [--for DURATION] [--wake] [--stdin | MESSAGE]"

type alertOptions struct {
	message  string
	duration time.Duration
	stdin    bool
	wake     bool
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

// alertWords recognizes an alert invocation, including an exact positional
// TV selector. Neither an empty nor a conflicting selector may use a default.
func (b *beam) alertWords(words []string, scene func(string) bool) ([]string, bool, error) {
	if args, ok := alertForm(words); ok {
		return args, true, nil
	}
	if len(words) > 1 && !isCommand(words[0]) && !scene(words[0]) {
		if args, ok := alertForm(words[1:]); ok {
			b.words = words[1:]
			if b.explicitTVSet && strings.TrimPrefix(b.explicitTV, "=") != words[0] {
				return args, true, errors.New("alert needs one exact TV name")
			}
			b.explicitTV, b.wantTV, b.explicitTVSet = words[0], words[0], true
			return args, true, nil
		}
	}
	return nil, false, nil
}

// A help flag anywhere before the literal text separator must not display an
// alert. This also lets help work with missing or malformed settings.
func alertHelpRequested(args []string) bool {
	for _, word := range args {
		if word == "--" {
			break
		}
		if word == "--help" || word == "-h" {
			return true
		}
	}
	return false
}

func parseAlert(args []string) (alertOptions, error) {
	var a alertOptions
	for len(args) > 0 {
		switch args[0] {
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
		case "--wake":
			a.wake = true
			args = args[1:]
		case "--stdin":
			if a.stdin {
				return a, errors.New(alertUsage)
			}
			a.stdin = true
			args = args[1:]
		default:
			if args[0] == "--" {
				args = args[1:]
			} else if strings.HasPrefix(args[0], "-") || slices.Contains(args, "--stdin") || slices.Contains(args, "--wake") {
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

// alertTarget selects the same exact configured record for display and
// offline explanation. Learned words must not replace its actual name.
func (b *beam) alertTarget(s *config.Dict, stdin bool) (*config.Dict, error) {
	names, tvs := config.TVs(s)
	selector := b.wantTV
	if b.explicitTVSet {
		selector = b.explicitTV
	} else if selector == "" {
		selector = s.Value("BEAM_TV")
	}
	name := strings.TrimPrefix(selector, "=")
	if !b.explicitTVSet && selector == "" && len(names) != 0 {
		name = names[0]
	}
	tv := tvs[name]
	if stdin && (!b.explicitTVSet || tv == nil) {
		return nil, errors.New("alert --stdin needs an explicit, exact TV name (-t NAME)")
	}
	if tv == nil {
		return nil, errors.New("alert needs an exact configured TV; run rimokon tvs or rimokon setup")
	}
	tv = tv.Copy()
	tv.Set("name", name)
	return tv, nil
}

func (b *beam) alert(ctx context.Context, args []string, snapshot config.DispatchSettings) int {
	a, err := parseAlert(args)
	if err != nil {
		fmt.Fprintln(b.stderr, naming.Command()+": "+err.Error())
		return 1
	}
	tv, err := b.alertTarget(snapshot.Values, a.stdin)
	if err != nil {
		fmt.Fprintln(b.stderr, naming.Command()+": "+err.Error())
		return 2
	}
	kind := tv.Value("kind")
	if !device.About(kind).Alerts {
		fmt.Fprintf(b.stderr, "%s: the %s (%s) can't show an alert; that works on an LG only\n", naming.Command(), tv.Value("name"), kind)
		return 2
	}
	msg, err := alertMessage(a, os.Stdin)
	if err != nil {
		fmt.Fprintln(b.stderr, naming.Command()+": "+err.Error())
		return 1
	}
	b.exportSnapshot(snapshot.Environment, tv)
	cfg := device.Config{Name: tv.Value("name"), Kind: kind, Host: tv.Value("host"), Fields: map[string]string{}}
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
		var err error
		if a.wake {
			err = c.wakeFirst(ctx, true)
		}
		if err == nil {
			err = alert.Alert(ctx, msg, alertLabel(msg), a.duration)
		}
		if err != nil {
			c.logErr = "alert failed"
			return c.notShown("alert", err)
		}
		return 0
	})
}

// explainAlert uses the alert's exact selection rather than the normal
// prefix and kind resolver. It never reads stdin, a pairing key's file, or the TV.
func (b *beam) explainAlert(args []string, positional string, snapshot config.DispatchSettings) (planning.Plan, int, bool) {
	var inner beam
	var outer []string
	if b.explicitTVSet {
		outer = append(outer, "-t", b.explicitTV)
	}
	if positional != "" {
		outer = append(outer, "-t", positional)
	}
	words, ok := inner.options(append(outer, args...))
	if !ok {
		return planning.Plan{}, 0, false
	}
	rest, alert, err := inner.alertWords(words, safeScene)
	if !alert {
		return planning.Plan{}, 0, false
	}
	plan := planning.New("alert")
	if alertHelpRequested(rest) {
		plan.Incomplete("help only; no alert would be sent")
		return plan, 0, true
	}
	if err != nil {
		plan.Refuse(err.Error())
		return plan, 2, true
	}
	if b.explicitTVSet && positional != "" && strings.TrimPrefix(b.explicitTV, "=") != positional {
		plan.Refuse("alert needs one exact TV name")
		return plan, 2, true
	}
	a, err := parseAlert(rest)
	if err != nil {
		plan.Refuse(err.Error())
		return plan, 1, true
	}
	tv, err := inner.alertTarget(snapshot.Values, a.stdin)
	if err != nil {
		plan.Refuse(err.Error())
		return plan, 2, true
	}
	kind := tv.Value("kind")
	if !knownKind(kind) || kind == "" {
		plan.Refuse("the selected TV has no supported kind")
		return plan, 2, true
	}
	target := planning.Target{Role: "tv", Name: tv.Value("name"), Kind: kind,
		Selection:     planning.TVSelection(inner.wantTV, tv, snapshot.Values),
		AddressSource: "unconfigured", Capability: "supported"}
	host := tv.Value("host")
	if host != "" {
		target.AddressSource = "configured"
	}
	if !device.About(kind).Alerts {
		target.Capability = "unsupported"
		plan.Targets = append(plan.Targets, target)
		plan.Refuse("this TV can't display an alert")
		return plan, 2, true
	}
	plan.Targets = append(plan.Targets, target)
	variable := config.AddressVariable(kind)
	if override := planning.ValueAfterExport(snapshot, variable); override != "" && override != host {
		plan.Refuse(variable + " points at a different TV")
		return plan, 1, true
	}
	if host == "" || strings.ContainsAny(host, "/@?#") {
		plan.Refuse("the TV needs a valid saved address")
		return plan, 1, true
	}
	if a.wake {
		plan.Notes = append(plan.Notes, wakeNote)
	}
	plan.Incomplete("pairing and screen state must be checked when the alert is sent")
	noPairingKey(&plan, kind, target.Name)
	return plan, 0, true
}
