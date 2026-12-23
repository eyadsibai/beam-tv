package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// A missing speaker may be asleep or hidden by a firewall. Its saved
// settings (including any TV link) still belong to the user.
func (b *beam) reportMissingSpeakers(s *config.Dict, found []discover.Device, want string) {
	names, speakers := config.Speakers(s)
	for _, name := range names {
		sp := speakers[name]
		host := sp.Value("host")
		if want != "" && host != want {
			continue
		}
		if !slices.ContainsFunc(found, func(d discover.Device) bool {
			return isSpeaker(d) && d.Kind == sp.Value("kind") && d.AtAddress(host)
		}) {
			fmt.Fprintf(b.stdout, "saved speaker '%s' wasn't found; keeping it\n", discover.Clean(name))
		}
	}
}

// saveSpeakers saves the speakers found that aren't yet, each named after its room.
func (b *beam) saveSpeakers(ctx context.Context, found []discover.Device) error {
	if len(found) == 0 {
		return nil
	}
	var list []string
	for _, d := range found {
		list = append(list, d.Name+" "+d.IP)
	}
	if yes, err := b.yes(ctx, "save the speakers found ("+strings.Join(list, ", ")+")?", true); !yes || err != nil {
		return err
	}
	for _, d := range found {
		s, err := config.Settings()
		if err != nil {
			return err
		}
		taken, _ := config.Speakers(s)
		name := freshName(d.Name, d.Kind, taken)
		if err := config.AddSpeaker(name, d.Kind, d.IP); err != nil {
			key, value := config.SpeakerSetting(s, name, d.Kind, d.IP)
			return b.cantSave(err, key+"="+py.ShellQuote(value))
		}
	}
	return nil
}

// offerSpeakers asks which speaker plays the sound of the TVs set up now, or, without one, of the
// current TV: those it asked about.
func (b *beam) offerSpeakers(ctx context.Context, names []string) (tvs []string, err error) {
	if len(names) == 0 {
		s, err := config.Settings()
		if err != nil {
			return nil, err
		}
		if tv, err := config.ResolveTV(s.Value("BEAM_TV"), s); err == nil && tv != nil {
			names = []string{tv.Value("name")}
		}
	}
	for _, tv := range names {
		if err := b.offerSpeaker(ctx, tv); err != nil {
			return nil, err
		}
	}
	return names, nil
}

// offerSpeaker asks which speaker plays a TV's sound, when it has none.
func (b *beam) offerSpeaker(ctx context.Context, tvName string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	names, speakers := config.Speakers(s)
	_, tvs := config.TVs(s)
	tv := tvs[tvName]
	if len(names) == 0 || tv == nil || config.LinkedSpeaker(tv) != "" {
		return nil
	}
	pick := names[0]
	if len(names) == 1 {
		if yes, err := b.yes(ctx, fmt.Sprintf("send %s's volume and mute to the speaker %s?", tvName, pick), true); !yes || err != nil {
			return err
		}
	} else {
		if !onTerminal(os.Stdin) {
			return nil
		}
		for i, n := range names {
			fmt.Fprintf(b.stdout, "  %d) %s — %s  (%s)\n", i+1, n, speakers[n].Value("host"), speakers[n].Value("kind"))
		}
		answer, err := b.ask(ctx, fmt.Sprintf("Which speaker plays %s's sound? [1-%d, Enter for the TV's own] ", tvName, len(names)))
		if err != nil {
			return err
		}
		i := choice(answer, len(names))
		if i < 0 {
			return nil
		}
		pick = names[i]
	}
	if err := config.LinkSpeaker(tvName, pick); err != nil {
		field := "speaker"
		if speakers[pick].Value("kind") == "sonos" {
			field = "sonos"
		}
		tv.Set(field, pick)
		return b.cantSave(err, config.TVPrefix+tvName+"="+py.ShellQuote(config.FormatTV(tv)))
	}
	return nil
}
