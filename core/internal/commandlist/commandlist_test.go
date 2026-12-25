package commandlist

import (
	"slices"
	"testing"
)

const help = `rimokon — your TVs

= tvs: the TVs set up
= speakers: the speakers set up | zsh: the speakers
  rimokon tvs | speakers      what's set up (a = b)
= vol: volume: the TV, or its speaker
= mute: mute | zsh:
= pipe
  rimokon vol | mute | pipe
    = not a command
`

func TestText(t *testing.T) {
	want := `rimokon — your TVs

  rimokon tvs | speakers      what's set up (a = b)
  rimokon vol | mute | pipe
    = not a command
`
	if got := Text(help); got != want {
		t.Errorf("Text: %q", got)
	}
	if got := Text("no newline at its end"); got != "no newline at its end" {
		t.Errorf("Text: %q", got)
	}
}

func TestCommands(t *testing.T) {
	want := []Command{
		{"tvs", "the TVs set up", "the TVs set up"},
		{"speakers", "the speakers set up", "the speakers"},
		{"vol", "volume: the TV, or its speaker", "volume: the TV, or its speaker"},
		{"mute", "mute", ""},
		{"pipe", "", ""},
	}
	if got := Commands(help); !slices.Equal(got, want) {
		t.Errorf("Commands: %q", got)
	}
}
