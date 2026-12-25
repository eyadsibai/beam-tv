package cli

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/screensetup"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const explainHelp = `rimokon explain [--json] <command...>
Show the TV or speaker a command would go to and why, without running it.
Use the same TV names, -t, -s and environment overrides as a normal command.
The plan marks what cannot be known from settings alone. Arguments and
addresses are omitted. --json prints the versioned plan for other tools.
`

// speakerOperation is the same routing predicate used by ordinary dispatch:
// explicit beam tv volume stays on the TV, because it is parsed after this.
func speakerOperation(o op, hasSpeaker bool) bool {
	return o == opSonos || hasSpeaker && (o == opVol || o == opMute || o == opUnmute)
}

func (b *beam) explain(args []string, positional string) int {
	b.logAs = "-"
	if len(args) == 1 && slices.Contains([]string{"--help", "-h"}, args[0]) {
		fmt.Fprint(b.stdout, explainHelp)
		return 0
	}
	asJSON := len(args) > 0 && args[0] == "--json"
	if asJSON {
		args = args[1:]
	}
	plan, code := b.makeExplainPlan(args, positional)
	if err := plan.Write(b.stdout, asJSON); err != nil {
		return 1
	}
	return code
}

func (b *beam) makeExplainPlan(args []string, positional string) (planning.Plan, int) {
	plan := planning.New("unknown")
	if positional != "" && safeScene(positional) {
		plan.Refuse("TV selector also names a scene; use -t TV with rimokon explain")
		return plan, 2
	}
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		var legacy config.LegacyConfig
		if errors.As(err, &legacy) {
			plan.Refuse("settings need migration; run rimokon settings migrate")
			return plan, config.LegacyConfigExit
		}
		// A parse error can quote an entire secret-bearing value.
		plan.Refuse("settings cannot be read or validated")
		var plain config.NotPlain
		var utf config.NotUTF8
		if errors.As(err, &plain) || errors.As(err, &utf) {
			return plan, 2
		}
		return plan, 1
	}

	if alert, code, ok := b.explainAlert(args, positional, snapshot); ok {
		return alert, code
	}

	// The real option parser already handles aliases and precedence.
	// The outer positional selector is resolved by the same name-only
	// rule as beam <tv> <command>, before inner options can override it.
	if positional != "" {
		name, ok := config.TVNamed(positional, snapshot.Values)
		if !ok {
			plan.Refuse("TV selection is missing or ambiguous")
			return plan, 1
		}
		b.wantTV = name
	}
	var outer []string
	if b.wantTV != "" {
		outer = append(outer, "-t", b.wantTV)
	}
	if b.wantSp != "" {
		outer = append(outer, "-s", b.wantSp)
	}
	inner := beam{}
	words, ok := inner.options(append(outer, args...))
	if !ok || len(words) == 0 {
		plan.Refuse("a command and all selector values are required")
		return plan, 2
	}
	if inner.wantTV != b.wantTV {
		positional = ""
	}
	// The name as it was typed: what's in outer is already matched to a TV, or from the environment
	own := beam{}
	if own.options(args); !own.explicitTVSet {
		inner.explicitTV = cmp.Or(positional, b.explicitTV)
	}
	return inner.explainWords(words, snapshot, positional)
}

// explainWords uses the ordinary parsers, config selectors and routing
// predicate. It opens a driver only to ask where it works (supportedHere): that touches no TV,
// file or network. It never calls dispatch, exportSnapshot,
// a scene runner or a child command.
func (b *beam) explainWords(words []string, snapshot config.DispatchSettings, outerName string) (planning.Plan, int) {
	plan := planning.New("unknown")
	s := snapshot.Values
	wantTV := b.wantTV
	positional := outerName != ""
	if positional {
		wantTV = outerName
	}
	if len(words) > 1 && !isCommand(words[0]) && !safeScene(words[0]) {
		if name, ok := config.TVNamed(words[0], s); ok {
			wantTV = words[0]
			positional = true
			b.explicitTV, b.wantTV, words = words[0], name, words[1:]
		}
	}
	if isCommand(words[0]) {
		plan.Command, plan.Verb = words[0], words[0]
	}
	if isOwn(words) ||
		slices.Contains([]string{"help", "-h", "--help", "version", "--version", "mpris", "scenes", "adapters", "mcp", "explain"}, words[0]) {
		plan.Incomplete("this command depends on local settings or runtime state")
		return plan, 0
	}
	l := classify(words)
	if l.private && !b.namesTVExactly(s) {
		plan.Refuse(errPrivateTV.Error())
		return plan, 2
	}
	tv, err := config.ResolveTV(b.wantTV, s)
	if err != nil {
		plan.Refuse(selectionError("TV", err))
		return plan, 2
	}
	speaker, err := b.speakerFor(l, snapshot, tv)
	if err != nil {
		plan.Refuse(selectionError("speaker", err))
		return plan, 2
	}
	kind := ""
	if tv != nil {
		kind = tv.Value("kind")
	}
	if !knownKind(kind) {
		plan.Refuse("the selected TV has an unknown kind")
		return plan, 1
	}
	if ownCommand(words) != "" {
		plan.Incomplete("this command depends on local settings or runtime state")
		return plan, 0
	}
	selection := planning.TVSelection(wantTV, tv, s)
	if positional && tv != nil && wantTV != tv.Value("name") {
		selection = "prefix"
	}
	o, rest, tool := l.op, l.rest, l.tool
	sp, spWhy, standalone := speaker.picked, speaker.why, speaker.standalone
	if speaker.noAddress(l) {
		plan.Refuse("the selected speaker has no address")
		return plan, 1
	}
	_, hasSpeaker := speakerOf(sp)
	if standalone && o == opStatusJSON && !hasSpeaker {
		kind := or(sp.Value("kind"), config.DefaultSpeakerKind)
		if _, ok := voiceForSpeaker(kind); !ok {
			kind = "unknown"
		}
		plan.Targets = append(plan.Targets, planning.SpeakerTarget(sp, s, spWhy, kind))
		plan.Incomplete("the selected speaker has no address")
		return plan, 0
	}
	if o == opReceiver || speakerOperation(o, hasSpeaker) || standalone && (o == opStatusJSON || o == opStatus) {
		if o == opSonos && len(rest) > 0 && sonosOwn[rest[0]] {
			plan.Verb = rest[0]
		}
		return explainSpeaker(plan, o, rest, sp, spWhy, s)
	}
	defaultLG := kind == ""
	if defaultLG {
		kind = config.DefaultKind
	}
	if o == opDevmode && b.wantTV == "" && len(rest) > 0 && rest[0] == "renew" {
		names, tvs := config.TVs(s)
		for _, name := range names {
			candidate := tvs[name]
			if kind := candidate.Value("kind"); device.About(kind).DevMode {
				plan.Targets = append(plan.Targets, planning.TVTarget(snapshot, candidate, "renewal_candidate", kind))
			}
		}
		if len(plan.Targets) > 0 {
			plan.Incomplete("the saved LG sessions determine which renewal candidates are used")
			return plan, 0
		}
	}
	if l.caster || tool && l.verb() == "cast" {
		plan.Incomplete("casting targets depend on the caster's options and media capabilities")
		return plan, 0
	}
	if l.searchesHere(kind) {
		plan.Incomplete("search depends on the local search provider")
		return plan, 0
	}
	if l.screen {
		plan.Targets = append(plan.Targets, planning.TVTarget(snapshot, tv, selection, kind))
		plan.Incomplete("wireless screen setup and availability depend on local and TV state")
		return plan, 0
	}
	verb := l.verb()
	if tool {
		o, rest = parseTool(kind, words[1:])
	}
	// The actual verb is useful to the reader. A tool's unknown or
	// free-form argument is never copied into the plan.
	if tvForm(words) && knownTVVerb(verb) {
		plan.Verb = verb
	}
	if o == opNone && !tool {
		if safeScene(words[0]) {
			plan.Command = "scene"
			plan.Incomplete("a scene needs its own step-by-step plan")
			return plan, 0
		}
		plan.Refuse("unknown command or scene")
		return plan, 1
	}
	// Execution opens the default LG driver without configured Name/Host
	// when the settings have neither a kind nor an address.
	if defaultLG {
		tv = nil
		selection = "discovery"
	}
	target := planning.TVTarget(snapshot, tv, selection, kind)
	if o == opDevmode && !device.About(kind).DevMode {
		target.Capability = "unsupported"
		plan.Targets = append(plan.Targets, target)
		plan.Refuse("Developer Mode is for LG webOS TVs")
		return plan, 1
	}
	voice := voiceOf(kind)
	if tool || reachesTool(o) {
		// First where the kind works, as dispatch does. (Another kind than LG's is refused a notice before.)
		if err := supportedHere(kind); err != nil && !l.notifying && o != opToolHelp && o != opStatus {
			target.Capability = "unsupported"
			plan.Targets = append(plan.Targets, target)
			plan.Refuse(err.Error())
			return plan, 1
		}
		if cant, _, refused := voice.refuses(verb); refused {
			target.Capability = "unsupported"
			plan.Targets = append(plan.Targets, target)
			plan.Refuse("the selected TV kind does not support this command")
			if cant != "" {
				return plan, 2
			}
			return plan, 1
		}
	}
	if voice.wrapper != "" && toWrapper(o) && !voice.wraps[verb] {
		target.Capability = "unsupported"
		plan.Targets = append(plan.Targets, target)
		plan.Refuse("the selected TV kind does not support this command")
		if l.notifying { // settle refuses it, for every kind alike
			return plan, 2
		}
		return plan, 1
	}
	if o == opTVUnknown || o == opNone && tool || o == opAppsAll && voice.noAppList {
		target.Capability = "unsupported"
		plan.Targets = append(plan.Targets, target)
		plan.Refuse("the selected TV kind does not support this command")
		if o == opAppsAll {
			return plan, 2
		}
		return plan, 1
	}
	switch o {
	case opVol, opMute, opUnmute, opOn, opOff, opStatus, opStatusJSON, opTVStatus, opToolStatus:
		target.Capability = "supported"
		if about := device.About(kind); len(about.SharedKeys) > 0 { // whichever TV it is
			if is, _ := device.Paired(kind, ""); is {
				plan.Incomplete("the " + about.Name + "'s pairing must be verified at execution")
			}
		}
	default:
		if _, wake := wakeOption(l.rest); wake && o == opNotify {
			plan.Notes = append(plan.Notes, wakeNote)
		}
		plan.Incomplete("command capability depends on the selected TV and its runtime state")
	}
	if !needsNoPairing(o) {
		// the key of the TV that was picked, wherever a variable has it (an unnamed one is yet to be found)
		noPairingKey(&plan, kind, cmp.Or(target.SelectedName, target.Name))
	}
	if target.AddressSource == "unconfigured" {
		plan.Incomplete("the TV address has to be found at execution")
	} else if target.AddressSource == "configured" && target.Name == "" {
		plan.Incomplete("the configured TV name cannot be determined")
	}
	plan.Targets = append(plan.Targets, target)
	if (o == opStatus || o == opStatusJSON) && hasSpeaker {
		cfg, _ := speakerOf(sp)
		speaker := planning.SpeakerTarget(sp, s, spWhy, cfg.Kind)
		if _, ok := voiceForSpeaker(cfg.Kind); ok {
			speaker.Capability = "supported"
		} else {
			plan.Incomplete("the speaker kind is unknown")
			speaker.Kind = "unknown"
		}
		if speaker.Name == "" && speaker.Selection != "address" {
			plan.Incomplete("the configured speaker name cannot be determined")
		}
		plan.Targets = append(plan.Targets, speaker)
	}
	return plan, 0
}

// needsNoPairing says that o is about pairing itself, or works without the TV's key.
func needsNoPairing(o op) bool {
	return slices.Contains([]op{opPair, opToolHelp, opTVHelp, opTVHost, opDevmode, opTVDevmode, opTestScreen}, o)
}

// noPairingKey has plan say that the TV called name has no pairing key here, when its kind keeps one.
// The TV isn't asked: one that lets this computer in without a key (some older Samsungs) has none either.
func noPairingKey(plan *planning.Plan, kind, name string) {
	if is, known := device.Paired(kind, name); known && !is && name != "" {
		plan.Incomplete("no pairing key for " + name + " is saved on this computer; if it isn't paired yet, run: " +
			screensetup.Command(name, "pair"))
	}
}

// supportedHere is why a kind's driver doesn't work on this system (device.Supporter), nil when it does.
// A variable for the tests alone.
var supportedHere = func(kind string) error {
	drv, err := device.Open(device.Config{Kind: kind})
	if err != nil {
		return nil // the kind's own refusal says it
	}
	if s, ok := drv.(device.Supporter); ok {
		return s.Supported()
	}
	return nil
}

func knownTVVerb(verb string) bool {
	if isCommand(verb) && verb != "" {
		return true
	}
	return slices.Contains([]string{"host", "foreground", "playing", "find", "adb", "moonlight", "hdmi", "launch", "ytsearch", "next", "prev"}, verb)
}

func explainSpeaker(plan planning.Plan, o op, args []string, sp *config.Dict, reason string, s *config.Dict) (planning.Plan, int) {
	only := false
	if o == opSonos {
		sp, only = planning.SonosChoice(sp, s)
		if sp == nil {
			plan.Refuse("pick a speaker or set one up")
			return plan, 1
		}
		if only {
			reason = "only_speaker"
		}
	}
	cfg, has := speakerOf(sp)
	if only {
		cfg.Kind = sp.Value("kind")
	}
	if !has {
		plan.Refuse("the selected speaker has no address")
		return plan, 1
	}
	target := planning.SpeakerTarget(sp, s, reason, cfg.Kind)
	if _, ok := voiceForSpeaker(cfg.Kind); !ok {
		target.Kind = "unknown"
		target.Capability = "unsupported"
		plan.Targets = append(plan.Targets, target)
		plan.Refuse("the selected speaker has an unknown kind")
		return plan, 1
	}
	if o == opVol && device.AboutSpeaker(cfg.Kind).NativeDB && len(args) == 1 && args[0] != "up" && args[0] != "down" {
		if _, err := parseDB(args[0]); err != nil {
			target.Capability = "unsupported"
			plan.Targets = append(plan.Targets, target)
			plan.Refuse(err.Error())
			return plan, 2
		}
	}
	if o == opReceiver {
		if !device.AboutSpeaker(cfg.Kind).NativeDB || !validReceiverAction(cfg.Kind, args) {
			target.Capability = "unsupported"
			plan.Targets = append(plan.Targets, target)
			plan.Refuse("the selected receiver or command is invalid")
			return plan, 1
		}
		target.Capability = "supported"
	} else if o == opSonos {
		if cfg.Kind != "sonos" || len(args) == 0 {
			target.Capability = "unsupported"
			plan.Targets = append(plan.Targets, target)
			plan.Refuse("the selected speaker or Sonos command is invalid")
			return plan, 1
		}
		if !sonosOwn[args[0]] {
			plan.Incomplete("this Sonos command depends on the optional tool")
		} else {
			target.Capability = "supported"
		}
	} else {
		target.Capability = "supported"
	}
	if target.Name == "" && target.Selection != "address" {
		plan.Incomplete("the configured speaker name cannot be determined")
	}
	plan.Targets = append(plan.Targets, target)
	return plan, 0
}

// Unknown selectors and malformed settings can contain free-form secrets.
// Emit only the error category; configured names are in the successful plan.
func selectionError(what string, err error) string {
	var lookup config.LookupError
	if errors.As(err, &lookup) && strings.HasPrefix(lookup.Why, "several match:") {
		return what + " selection is ambiguous"
	}
	return what + " selection is missing or invalid"
}

func safeScene(word string) bool {
	return word != "" && word != "." && word != ".." && !strings.ContainsAny(word, "/\\\x00") && isScene(word)
}
