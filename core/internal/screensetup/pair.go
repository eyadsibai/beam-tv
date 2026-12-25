package screensetup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/doctor"
)

const tries = 3

// ToPair is what Setup.Screen is told to turn the screen on for a TV that isn't paired yet.
const ToPair = "pair"

// Pair pairs Moonlight on the TV with Sunshine: Beam opens Moonlight, the user types the PIN
// the TV shows, and Beam gives it to Sunshine. It says what went wrong, but for an error.
func (s *Setup) Pair(ctx context.Context) (paired bool, err error) {
	s.conf = sunshineConf(s.Sunshine)
	a := &api{port: s.webPort(), cert: s.confFile("cert", "credentials/cacert.pem")}
	s.say("opening Moonlight on the TV (" + s.cmd("screen on") + ")...")
	if !s.Screen(ctx, ToPair) {
		if ctx.Err() == nil {
			s.say("rimokon screen pair: " + s.cmd("screen on") + " didn't start; see what it said above")
		}
		return false, ctx.Err()
	}
	if err := waitFor(ctx, a.port); err != nil {
		return false, err
	}
	if err := s.login(ctx, a); err != nil {
		return false, err
	}
	s.say("On the TV, in Moonlight, pick this computer (" + thisComputer() + "); Moonlight shows a PIN.")
	name := s.TV.Value("name")
	for i := range tries {
		pin, err := s.askPIN(ctx)
		if err != nil {
			return false, err
		}
		waiting, listed, err := a.waiting(ctx)
		if err != nil {
			return false, err
		}
		var tv pairing
		if listed {
			if len(waiting) == 0 {
				s.say("Sunshine has no pairing waiting: in Moonlight on the TV, pick this computer, then type the PIN it shows")
				continue
			}
			if tv, err = s.pick(ctx, waiting); err != nil {
				return false, err
			}
		}
		switch done, err := a.pin(ctx, pin, name, tv.id); {
		case err != nil:
			return false, err
		case done:
			s.say("paired: Sunshine knows the TV as "+name+". On the TV, pick Desktop to start;",
				"from now on, "+s.cmd("screen on")+" opens Moonlight straight into the stream.")
			return true, nil
		case i < tries-1:
			s.say("Sunshine didn't take it: the PIN was wrong, or Moonlight stopped waiting. " +
				"In Moonlight on the TV, pick this computer again for a new PIN.")
		}
	}
	s.say("not paired; run " + s.cmd("screen pair") + " to try again")
	return false, nil
}

// waitFor waits for Sunshine's web API to answer: it has just been started.
func waitFor(ctx context.Context, port int) error {
	for end := time.Now().Add(startWait); !doctor.Answers(ctx, localhost, port); {
		if time.Now().After(end) {
			return failf("Sunshine isn't answering on port %d; see: journalctl --user -u tv-sunshine", port)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(startWait / 40):
		}
	}
	return nil
}

func thisComputer() string {
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	return host
}

// login signs in with the user's Sunshine login, asked for here, used for this pairing and then
// forgotten: Sunshine keeps only a hash of it. With none yet it makes one, after a yes; it never
// changes one there is.
func (s *Setup) login(ctx context.Context, a *api) error {
	err := a.signedIn(ctx) // without a login, Sunshine says whether it has one
	if errors.Is(err, errNoLogin) {
		return s.makeLogin(ctx, a)
	} else if !errors.Is(err, errBadLogin) {
		return err
	}
	s.say("Sunshine's login (the one for https://localhost:47990; Rimokon doesn't keep it):")
	for i := range tries {
		name, err := s.ask(ctx, "  username: ")
		if err != nil {
			return err
		}
		if a.password, err = s.secret(ctx, "  password: "); err != nil {
			return err
		}
		a.user = strings.TrimSpace(name)
		if err = a.signedIn(ctx); !errors.Is(err, errBadLogin) {
			return err
		}
		a.user, a.password = "", ""
		if i < tries-1 {
			s.say("Sunshine turned those down; try again")
		}
	}
	return failf("%v. Forgot them? Stop Sunshine (%s), then: sunshine --creds <username> <password>", errBadLogin, s.cmd("screen off"))
}

func (s *Setup) makeLogin(ctx context.Context, a *api) error {
	s.say("Sunshine has no login yet, and needs one to pair. It's Sunshine's own (for https://localhost:47990);",
		"Rimokon doesn't keep it.")
	if yes, err := s.yes(ctx, "make one now?"); err != nil {
		return err
	} else if !yes {
		return failf("%v: open https://localhost:47990 to make one, then: %s", errNoLogin, s.cmd("screen pair"))
	}
	def := userName()
	name, err := s.ask(ctx, "  username ["+def+"]: ")
	if err != nil {
		return err
	}
	name = or(strings.TrimSpace(name), def)
	password, err := s.newPassword(ctx)
	if err != nil {
		return err
	}
	if made, err := a.createLogin(ctx, name, password); err != nil {
		return err
	} else if !made {
		return failf("Sunshine didn't take the new login")
	}
	a.user, a.password = name, password
	if err := a.signedIn(ctx); err != nil {
		return err
	}
	s.say("made Sunshine's login")
	return nil
}

// newPassword is typed twice, the same.
func (s *Setup) newPassword(ctx context.Context) (string, error) {
	for range tries {
		password, err := s.secret(ctx, "  password: ")
		if err != nil {
			return "", err
		}
		if password == "" {
			s.say("the password can't be empty")
			continue
		}
		again, err := s.secret(ctx, "  the same again: ")
		if err != nil {
			return "", err
		}
		if again == password {
			return password, nil
		}
		s.say("those don't match; again")
	}
	return "", failf("no login made")
}

func userName() string {
	name := cmp.Or(os.Getenv("LOGNAME"), os.Getenv("USER"))
	if u, err := user.Current(); name == "" && err == nil {
		name = u.Username
	}
	return name
}

var fourDigits = regexp.MustCompile(`^[0-9]{4}$`)

func (s *Setup) askPIN(ctx context.Context) (string, error) {
	for {
		pin, err := s.ask(ctx, "type the PIN shown on the TV: ")
		if pin = strings.TrimSpace(pin); err != nil || fourDigits.MatchString(pin) {
			return pin, err
		}
		s.say("the PIN is the 4 digits Moonlight shows on the TV")
	}
}

// pick is the pairing that's the TV's: the one from its address, else the only one, else asked.
func (s *Setup) pick(ctx context.Context, waiting []pairing) (pairing, error) {
	var mine []pairing
	for _, p := range waiting {
		if p.address != "" && p.address == s.TV.Value("host") {
			mine = append(mine, p)
		}
	}
	if len(mine) == 1 {
		return mine[0], nil
	}
	if len(waiting) == 1 {
		return waiting[0], nil
	}
	for i, p := range waiting {
		s.say(fmt.Sprintf("  %d) %s at %s", i+1, or(p.name, "Moonlight"), or(p.address, "?")))
	}
	for {
		answer, err := s.ask(ctx, fmt.Sprintf("which is the TV? [1-%d] ", len(waiting)))
		if err != nil {
			return pairing{}, err
		}
		if n, err := strconv.Atoi(strings.TrimSpace(answer)); err == nil && n >= 1 && n <= len(waiting) {
			return waiting[n-1], nil
		}
	}
}
