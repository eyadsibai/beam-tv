package ci

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// What a kind of TV or speaker is like is its driver's to say (device.Kind, device.SpeakerKind, or an
// interface), and how rimokon tv words it is cli's voices' (#848). So the rest of the program doesn't
// name kinds, but for what's here, each with its reason: "<file> <declaration>: <the names in it, in
// order>". A name that isn't here fails the test, and so does a line that nothing needs any more.
var kindNames = []struct {
	why string
	in  []string
}{
	{"the words of the website's page for each kind; what works is asked of device.Kind", []string{
		"tvpages/tvpages.go pages: lg samsung androidtv roku chromecast dlna cec",
	}},
	{"the ContentDirectory library protocol, independent of the receiving TV", []string{
		"shared/library/library.go DLNAKind: dlna",
	}},
	{"how a video is sent, over DLNA or Google Cast, and not a kind", []string{
		"caster/broadcast.go queuePlayer.newBroadcast: dlna chromecast chromecast",
		"caster/command.go command.parse: chromecast chromecast",
		"caster/command.go command.via: dlna chromecast dlna",
		"caster/member.go member.cast: chromecast",
		"caster/player.go newPlayer: dlna",
		"caster/queue.go queuePlayer.loadQueue: chromecast chromecast",
		"caster/queue.go savedQueue: dlna",
		"caster/start.go queuePlayer.start: dlna dlna chromecast chromecast chromecast",
		"caster/takeover.go client.takeoverAdd: dlna chromecast chromecast",
		"caster/takeover.go Service.do: dlna chromecast chromecast",
		"caster/tv.go tv.cast: chromecast",
	}},
	{"the kinds' and speakers' words in rimokon tv, vol and mute: this is their table", []string{
		"cli/voice.go voices: roku lg samsung chromecast chromecast dlna dlna cec androidtv androidtv",
		"cli/speaker.go speakerVoices: sonos sonos heos musiccast",
	}},
	{"the steps that setup takes the user through to pair each kind; DLNA says it's there by its state", []string{
		"cli/setup_pair.go beam.pairNew: lg samsung samsung samsung androidtv androidtv chromecast cec",
		"cli/setup_pair.go beam.asksTV: dlna dlna",
	}},
	{"looking for HDMI-CEC adapters on this computer", []string{
		"cli/adapters.go beam.adapters: cec",
		"cli/setup.go beam.onHDMI: cec cec cec",
	}},
	{"an HDMI-CEC TV's address has the adapter and the device on it", []string{
		"planning/plan.go TVTarget: cec",
		"sleeptimer/tv.go TVOf: cec",
		"shared/config/setup.go TVSetup.AddTV: cec",
	}},
	{"rimokon status says nothing was wrong while another command has the adapter, or it stalls", []string{
		"cli/commands.go command.status: cec",
	}},
	{"another TV at the same address: these kinds' drivers go by the MAC address saved, so setup asks and saves the new one", []string{
		"cli/setup_names.go toldApart: lg samsung",
	}},
	{"MENU opens the settings with panel care on an LG", []string{
		"cli/test_screen.go command.testScreen: lg",
	}},
	{"the two ways to drive Moonlight on the TV", []string{
		"cli/wireless.go beam.screenTV: lg androidtv",
	}},
	{"rimokon sonos is for a Sonos alone, and soco-cli does the rest of it", []string{
		"cli/explain.go explainSpeaker: sonos",
		"cli/speaker.go beam.sonos: sonos",
		"cli/volume_policy.go beam.sonosDelegationAllowed: sonos",
	}},
	{"a word that isn't a kind: the command sonos, or that tool's name", []string{
		"cli/cli.go commandWords: sonos",
		"cli/parse.go parse: sonos",
		"cli/soco.go beam.soco: sonos sonos",
		"web/actions.go Beam.media: sonos",
		"demo/commands.go authorize: sonos",
		"shared/rimokonlog/rimokonlog.go commands: sonos",
		"shared/rimokonlog/rimokonlog.go Name: sonos",
	}},
	{"the demo profile names its two fixed simulators, as a saved configuration would", []string{
		"demo/profile.go profile.writeSettings: lg sonos",
	}},
	{"the name of a command that's gone", []string{
		"doctor/units.go removedTools: androidtv",
	}},
	{"the dlna command drives a TV by its address alone, whatever its kind", []string{
		"dlna/main.go toolAudioTarget: dlna",
	}},
	{"which kinds share a volume, and so its lock and its limits", []string{
		"device/volume_policy.go AudioTarget.policyLockNames: heos cec musiccast",
		"device/volume_policy.go AudioTarget.matches: cec cec musiccast heos",
	}},
	{"the IDs of the apps that Rimokon knows, one list for each system", []string{
		"shared/apps/apps.go catalogIDs: samsung androidtv roku",
		"shared/apps/favourites.go Check: lg samsung dlna cec chromecast androidtv samsung lg",
	}},
	{"what a device found on the network is", []string{
		"shared/discover/devices.go order: chromecast dlna sonos heos musiccast",
		"shared/discover/identify.go candidates.at: chromecast dlna androidtv androidtv samsung androidtv",
		"shared/discover/identify.go kindOf: roku lg lg heos musiccast samsung samsung sonos sonos androidtv lg chromecast dlna",
		"shared/discover/identify.go deviceOf: chromecast chromecast lg androidtv androidtv chromecast lg samsung androidtv lg samsung",
		"shared/discover/speakers.go speakerDescription: dlna sonos sonos heos heos musiccast musiccast",
		"shared/discover/speakers.go sonosDescription: sonos",
	}},
	{"the names that the settings and the environment have for the kinds", []string{
		"shared/config/kinds.go OwnKinds: lg samsung androidtv roku chromecast dlna cec",
		"shared/config/kinds.go OwnSpeakerKinds: sonos heos musiccast",
		"shared/config/kinds.go ReceiverKind: denon-avr",
		"shared/config/kinds.go DefaultKind: lg",
		"shared/config/kinds.go DefaultSpeakerKind: sonos",
		"shared/config/kinds.go notCast: dlna",
		"shared/config/settings.go TVKinds: lg lg lg lg samsung samsung samsung samsung androidtv androidtv androidtv androidtv roku roku roku dlna dlna dlna chromecast chromecast chromecast chromecast cec cec cec cec",
		"shared/config/settings.go AddressVariable: lg samsung androidtv roku chromecast dlna cec",
		"shared/config/settings.go SpeakerKinds: sonos sonos heos heos heos heos musiccast musiccast musiccast",
	}},
	{"the vendor in a device-info XML reply", []string{
		"shared/rokuecp/info.go Info.Valid: roku roku",
	}},
	{"a TV's speaker is under sonos in older settings and in status's JSON, when a Sonos was all it could be", []string{
		"cli/setup_speakers.go beam.offerSpeaker: sonos sonos",
		"cli/status.go command.statusJSON: sonos sonos sonos",
		"shared/config/cmd.go ListTVsFrom: sonos",
		"shared/config/dict.go Dict.Record: sonos",
		"shared/config/edit.go LinkSpeaker: sonos sonos",
		"shared/config/legacy.go convertLegacy: sonos sonos sonos",
		"shared/config/merge.go linkFields: sonos",
		"shared/config/setup.go SpeakerSetting: sonos",
		"shared/config/toml.go parseRecord: sonos",
		"shared/config/toml_edit.go editTOMLRecord: sonos sonos sonos",
		"shared/config/tvs.go Speakers: sonos",
		"shared/config/tvs.go LinkedSpeaker: sonos",
		"shared/config/write.go change.saveTV: sonos sonos sonos",
	}},
}

// kindNamesOf are the declarations of a file that name kinds, as kindNames has them.
func kindNamesOf(path string, src any) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var found []string
	in := func(name string, n ast.Node) {
		var names []string
		ast.Inspect(n, func(n ast.Node) bool {
			if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
				s, _ := strconv.Unquote(l.Value)
				if slices.Contains(config.OwnKinds, s) || slices.Contains(config.OwnSpeakerKinds, s) {
					names = append(names, s)
				}
			}
			return true
		})
		if names != nil {
			found = append(found, fmt.Sprintf("%s %s: %s", path, name, strings.Join(names, " ")))
		}
	}
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil {
				of := d.Recv.List[0].Type
				if p, ok := of.(*ast.StarExpr); ok {
					of = p.X
				}
				if id, ok := of.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			in(name, d)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.ValueSpec:
					in(s.Names[0].Name, s)
				case *ast.TypeSpec:
					in(s.Name.Name, s)
				}
			}
		}
	}
	return found, nil
}

func TestKindNamesOf(t *testing.T) {
	got, err := kindNamesOf("a.go", `package a
import "dlna"
var x, words = map[string]bool{"cec": true, "lgtv": true}, 1
const none = "LG"
func (b *beam) run(kind string) bool { return kind != "lg" && kind != "heos" }
func plain() { say("an lg") }`)
	want := []string{"a.go x: cec", "a.go beam.run: lg heos"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}

func TestOnlyDriversNameKinds(t *testing.T) {
	left := map[string]bool{}
	for _, e := range kindNames {
		if e.why == "" {
			t.Errorf("no reason for %q", e.in)
		}
		for _, line := range e.in {
			if left[line] {
				t.Errorf("listed twice: %s", line)
			}
			left[line] = true
		}
	}
	files := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel("..", path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() { // the drivers themselves, and the tests' TVs and tools
			if slices.Contains([]string{"drivers", "sim", "contract", "e2e"}, rel) || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		files++
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found, err := kindNamesOf(rel, src)
		for _, line := range found {
			if !left[line] {
				t.Errorf("this names a kind, which is for its driver to say (device.Kind); or list it here with its reason:\n\t%s", line)
			}
			delete(left, line)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Errorf("read %d files only", files)
	}
	for line := range left {
		t.Errorf("nothing needs this any more, or its names changed: %s", line)
	}
}
