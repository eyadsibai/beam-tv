package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// typed makes stdin a terminal that passes on what's typed as it is, a \r too, and types text.
func typed(t *testing.T, text string) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo-terminals:", err)
	}
	t.Cleanup(func() { master.Close() })
	var unlock, n int32
	for req, arg := range map[uintptr]*int32{syscall.TIOCSPTLCK: &unlock, syscall.TIOCGPTN: &n} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), req, uintptr(unsafe.Pointer(arg))); e != 0 {
			t.Fatal(e)
		}
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	raw, err := term.Get(tty.Fd())
	if err != nil {
		t.Fatal(err)
	}
	term.MakeRaw(raw)
	if err := term.Set(tty.Fd(), raw); err != nil {
		t.Fatal(err)
	}
	was := os.Stdin
	t.Cleanup(func() { os.Stdin = was })
	os.Stdin = tty
	if _, err := io.WriteString(master, text); err != nil {
		t.Fatal(err)
	}
}

// An answer may end in \r\n (one that expect types, say): the \r isn't part of it.
func TestAnswersThatEndInCRLF(t *testing.T) {
	setupBox(t, "")
	b := &beam{stdout: io.Discard, stderr: io.Discard}
	for _, c := range []struct {
		answer    string
		def, want bool
	}{{"\r\n", true, true}, {"\r\n", false, false}, {"n\r\n", true, false}, {"y\r\n", false, true}, {"\n", true, true}} {
		typed(t, c.answer)
		if got, err := b.yes(context.Background(), "well?", c.def); got != c.want || err != nil {
			t.Errorf("%q, by default %v: %v, %v", c.answer, c.def, got, err)
		}
	}
	tv := discover.Device{IP: "192.0.2.9", Kind: "dlna", Name: "Bravia"}
	for answer, want := range map[string]string{"\r\n": "dlna", "Den\r\n": "den"} {
		typed(t, answer)
		if got, _, err := b.askName(context.Background(), tv, nil); got != want || err != nil {
			t.Errorf("%q: %q, %v", answer, got, err)
		}
		typed(t, answer)
		if got, err := b.ask(context.Background(), "name?"); got+"\r\n" != answer || err != nil {
			t.Errorf("%q: %q, %v", answer, got, err)
		}
	}
}

// Non-ASCII names in beam setup: accented letters fold to plain a-z and are shown before
// saving; names where nothing is left (Arabic, Chinese, Cyrillic) ask again instead of
// falling back to the kind; names that would drop letters ask for confirmation first.
func TestAskNameNonASCII(t *testing.T) {
	tv := discover.Device{IP: "192.0.2.9", Kind: "dlna", Name: "Bravia"}
	for _, c := range []struct {
		name   string
		conf   string
		taken  []string
		input  string
		want   string
		says   []string
		absent []string
	}{
		{
			name:   "accented letters folded and shown",
			input:  "Salon d'été\n",
			want:   "salon_d_ete",
			says:   []string{"using salon_d_ete (names are a-z, 0-9 and _)\n"},
			absent: []string{"use salon_d_ete?"},
		},
		{
			name:  "Arabic name asks again instead of using kind",
			input: "غرفة\nden\n",
			want:  "den",
			says:  []string{"names are a-z, 0-9 and _; pick another name\n"},
		},
		{
			name:  "Chinese name asks again instead of using kind",
			input: "客厅\nliving\n",
			want:  "living",
			says:  []string{"names are a-z, 0-9 and _; pick another name\n"},
		},
		{
			name:  "Cyrillic name asks again instead of using kind",
			input: "кухня\nkitchen\n",
			want:  "kitchen",
			says:  []string{"names are a-z, 0-9 and _; pick another name\n"},
		},
		{
			name:  "dropped letters declined then replaced",
			input: "TV 客厅\nn\nliving\n",
			want:  "living",
			says:  []string{"names are a-z, 0-9 and _; use tv? [y/N] "},
		},
		{
			name:  "dropped Arabic letters confirmed",
			input: "غرفة 1\ny\n",
			want:  "1",
			says:  []string{"names are a-z, 0-9 and _; use 1? [y/N] "},
		},
		{
			name:  "overlong ASCII name mentions 24-character limit",
			input: "a_very_long_living_room_tv\ny\n",
			want:  "a_very_long_living_room",
			says:  []string{"names are at most 24 characters; use a_very_long_living_room? [y/N] "},
		},
		{
			name:  "overlong name with dropped letters mentions both",
			input: "a_very_long_living_room_tv 客厅\ny\n",
			want:  "a_very_long_living_room",
			says:  []string{"names are a-z, 0-9 and _ (up to 24 characters); use a_very_long_living_room? [y/N] "},
		},
		{
			name:   "folded name colliding with taken TV rejects without saying using",
			taken:  []string{"salon_d_ete"},
			input:  "Salon d'été\nliving\n",
			want:   "living",
			says:   []string{"salon_d_ete is the TV you've just set up; give this one another name\n"},
			absent: []string{"using salon_d_ete"},
		},
		{
			name:   "dropped name colliding with taken TV rejects before asking use",
			taken:  []string{"tv"},
			input:  "TV 客厅\nliving\n",
			want:   "living",
			says:   []string{"tv is the TV you've just set up; give this one another name\n"},
			absent: []string{"use tv?"},
		},
		{
			name:  "emoji with ASCII asks before dropping",
			input: "📺 tv\ny\n",
			want:  "tv",
			says:  []string{"names are a-z, 0-9 and _; use tv? [y/N] "},
		},
		{
			name:  "emoji alone asks again instead of using kind",
			input: "📺\nden\n",
			want:  "den",
			says:  []string{"names are a-z, 0-9 and _; pick another name\n"},
		},
		{
			name:   "folded name colliding with saved TV asks overwrite without saying using when declined",
			conf:   "[tv.kuche]\nkind = 'lg'\nhost = '192.0.2.8'\n",
			input:  "Küche\nn\nliving\n",
			want:   "living",
			says:   []string{"you already have a TV named kuche (lg at 192.0.2.8). Replace it with this one? [y/N] "},
			absent: []string{"using kuche"},
		},
		{
			name:  "folded name replacing saved TV prints using after confirmation",
			conf:  "[tv.kuche]\nkind = 'lg'\nhost = '192.0.2.8'\n",
			input: "Küche\ny\n",
			want:  "kuche",
			says: []string{
				"you already have a TV named kuche (lg at 192.0.2.8). Replace it with this one? [y/N] ",
				"using kuche (names are a-z, 0-9 and _)\n",
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			setupBox(t, c.conf)
			var errs strings.Builder
			b := &beam{stdout: io.Discard, stderr: &errs}
			typed(t, c.input)
			got, _, err := b.askName(context.Background(), tv, c.taken)
			if err != nil || got != c.want {
				t.Fatalf("askName = %q, %v (want %q)\nstderr:\n%s", got, err, c.want, errs.String())
			}
			for _, s := range c.says {
				if !strings.Contains(errs.String(), s) {
					t.Errorf("stderr missing %q:\n%s", s, errs.String())
				}
			}
			for _, s := range c.absent {
				if strings.Contains(errs.String(), s) {
					t.Errorf("stderr unexpectedly has %q:\n%s", s, errs.String())
				}
			}
		})
	}
}
