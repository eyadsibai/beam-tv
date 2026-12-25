//go:build linux || darwin

package linuxapp

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The bar's Service, run in Node: its own functions and bindings, with the processes and
// timers stood in for. Picking a TV in the panel changes only what the panel controls, and
// every command names its TV, the one it was meant for even when another is picked first.

func barService(t *testing.T) string {
	return readSource(t, ".config", "omarchy", "plugins", "eyad.rimokon", "Service.qml")
}

// qmlBlock is the text from start to the first line at indent that closes it.
func qmlBlock(t *testing.T, src, start, indent string) string {
	t.Helper()
	at := strings.Index(src, start)
	if at < 0 {
		t.Fatalf("no %q in the bar's Service", start)
	}
	if line, _, _ := strings.Cut(src[at:], "\n"); strings.Count(line, "{") == strings.Count(line, "}") {
		return line // a function on one line
	}
	end := strings.Index(src[at:], "\n"+indent+"}\n")
	if end < 0 {
		t.Fatalf("no end of %q", start)
	}
	return src[at : at+end+len("\n"+indent+"}")]
}

func barScript(t *testing.T, scenario string) string {
	t.Helper()
	src := barService(t)
	var b strings.Builder
	b.WriteString(`String.prototype.arg = function(v) { return this.replace(/%\d/, v) };
const later = []; const Qt = { callLater(f) { later.push(f) } };
const strings = { t(k) { return k + " %1" } };
const timer = () => ({ running: false, restart() { this.running = true }, stop() { this.running = false } });
const volumeDebounce = timer(), powerSettle = timer(), screenSettle = timer(), statusClear = timer(), errorHold = timer(), delayedRefresh = timer(), moveClear = timer();
const actionProcess = { running: false, command: null }, volumeProcess = { running: false, command: null };
const statusProcess = { running: false, command: null, forSelected: "", forSpeaker: "", exited: false };
const actionOut = { text: "" }, actionErr = { text: "" }, volumeErr = { text: "" }, statusErr = { text: "" };
const root = { loaded: true, missingCli: false, migrationPending: false, selected: "", tv: { id: "den" }, sonos: {}, tvs: [{ id: "den", kind: "lg", default: true }, { id: "bedroom", kind: "lg", default: false }],
  moveSaid: "", moveFailed: false, _volume: -1, _muted: -1, _tvPower: -1, _screenActive: -1, sleepEnd: 0, lastError: "", heldError: "", actionStatus: "", runningLabel: "", actionKind: "",
  _refreshAgain: false, _volumeFor: "", _volumeSpeakerFor: "", _pendingVolume: null, _steps: [], speakerBrand: "Sonos",
  speakers: [], pickedSpeaker: "", speakerChosen: false, speakerGone: false, setup: { configured: true },
  logFailure() {}, log() {}, statusFailure() {}, applyStatus() {} };
`)
	for _, name := range []string{"tvReachable", "canControlTV", "sonosReachable", "speakerMode", "playback", "canPlayPause", "canPlay", "canPause", "standaloneSpeaker", "canControlAudio", "sonosMuted", "hasSonos", "muted", "target", "defaultTv", "canMakeDefault", "targetLabel", "tvOn", "moveTargets"} {
		m := regexp.MustCompile(`(?m)^  readonly property \S+ ` + name + `: (.*)$`).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("no binding %s", name)
		}
		b.WriteString("Object.defineProperty(root, " + `"` + name + `"` + ", { get() { with (root) { return (" + m[1] + ") } } });\n")
	}
	b.WriteString("with (root) {\n")
	for _, name := range []string{"targetedFor", "targeted", "tvLabel", "brandOf", "speakerLabel", "selectTv", "selectSpeaker", "takeSpeaker", "askedSpeaker", "speakerPlay", "makeDefault", "refresh", "run", "setTvPower", "setVolume", "toggleMute", "runVolume", "rollbackVolume", "holdError", "nextStep", "moveTo", "moveEnded"} {
		fn := qmlBlock(t, src, "  function "+name+"(", "  ")
		b.WriteString("root." + name + " = " + strings.TrimSpace(fn) + "\n")
	}
	b.WriteString("}\n")
	debounce := regexp.MustCompile(`id: volumeDebounce\s+interval: \d+\s+onTriggered: (.*)\n`).FindStringSubmatch(src)
	if debounce == nil {
		t.Fatal("no volume debounce")
	}
	b.WriteString("function fireDebounce() { volumeDebounce.running = false; " + debounce[1] + " }\n")
	volumeExit := qmlBlock(t, src[strings.Index(src, "id: volumeProcess"):], "onExited: function(code) {", "    ")
	b.WriteString("const volumeExited = function(code) { with (volumeProcess) { (" + strings.TrimPrefix(volumeExit, "onExited: ") + ").call(volumeProcess, code) } }\n")
	actionExit := qmlBlock(t, src[strings.Index(src, "id: actionProcess"):], "onExited: function(code) {", "    ")
	b.WriteString("const actionExited = function(code) { with (actionProcess) { running = false; (" + strings.TrimPrefix(actionExit, "onExited: ") + ").call(actionProcess, code) } }\n")
	statusExit := qmlBlock(t, src[strings.Index(src, "id: statusProcess"):], "onExited: function(code) {", "    ")
	b.WriteString("const statusExited = function(code) { with (statusProcess) { (" + strings.TrimPrefix(statusExit, "onExited: ") + ").call(statusProcess, code) } }\n")
	b.WriteString(`const want = (what, got, expected) => { if (JSON.stringify(got) !== JSON.stringify(expected)) throw Error(what + ": " + JSON.stringify(got) + ", want " + JSON.stringify(expected)) };
`)
	b.WriteString(scenario)
	return b.String()
}

func runNode(t *testing.T, script string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("RIMOKON_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatal("the Linux app job needs Node for the bar's handlers")
		}
		t.Skip("needs node")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-")
	cmd.Env = []string{"HOME=" + t.TempDir(), "BEAM_NO_DISCOVERY=1"}
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestBarPickingATVIsNotBeamUse(t *testing.T) {
	runNode(t, barScript(t, `
want("starts on the default", root.target, "den");
want("nothing to make default", root.canMakeDefault, false);
root.selectTv("bedroom");
want("picked", root.target, "bedroom");
want("no action for a pick", actionProcess.command, null);
want("status for the pick", statusProcess.command, ["beam", "-t", "=bedroom", "status", "--json"]);
want("nothing known of den shows as bedroom", root.tv, { id: "bedroom" });
want("Make default offered", root.canMakeDefault, true);
statusProcess.running = false;
root.setTvPower(false);
want("power names the TV", actionProcess.command, ["beam", "-t", "=bedroom", "tv", "off"]);
actionProcess.running = false;
root.makeDefault();
want("Make default", actionProcess.command, ["beam", "use", "=bedroom"]);
`))
}

// The panel offers the other TVs, and shows all that the move said, not as an error of the TV's.
func TestBarMovesToAnotherTV(t *testing.T) {
	runNode(t, barScript(t, `
const ids = () => root.moveTargets.map((t) => t.id);
want("the other TV", ids(), ["bedroom"]);
root.tv = { id: "den", on: false };
want("none from one that's off", ids(), []);
root.tv = { id: "den", on: true };
root.moveTo("den"); root.moveTo("attic");
want("only to those", actionProcess.command, null);
root.moveTo("bedroom");
want("the move", actionProcess.command, ["beam", "-t", "=den", "move", "=bedroom"]);
want("while it runs", [root.moveSaid, root.actionStatus], ["service.moving den", "service.running service.action.move bedroom"]);
actionOut.text = "Moving playback from den to bedroom…\nIt plays on bedroom.\n";
actionExited(0);
want("moved", [root.moveSaid, root.moveFailed, root.actionStatus, root.lastError, moveClear.running], ["It plays on bedroom.", false, "", "", true]);
root.moveTo("bedroom");
want("it stays while the next one runs", moveClear.running, false);
actionErr.text = "rimokon: den shows live TV\n";
actionExited(1);
want("refused", [root.moveSaid, root.moveFailed, root.lastError], ["den shows live TV", true, ""]);
root.moveTo("bedroom"); actionErr.text = ""; actionExited(1);
want("no reason given", root.moveSaid, "service.failed service.action.move bedroom");
`))
}

func TestBarDelayedVolumeGoesToTheTVItWasFor(t *testing.T) {
	runNode(t, barScript(t, `
root.setVolume(30);
want("debounced", volumeDebounce.running, true);
statusProcess.running = true; statusProcess.forSelected = "";
root.selectTv("bedroom");
want("asks again once the poll ends", root._refreshAgain, true);
want("the level set for den went to den", volumeProcess.command, ["beam", "-t", "=den", "vol", "30"]);
want("and isn't sent again", volumeDebounce.running, false);
volumeProcess.running = true;
root.toggleMute();
want("queued", root._pendingVolume, { args: ["mute"], target: "bedroom", speaker: "" });
root.selectTv("den");
volumeProcess.running = false;
volumeExited(0);
want("mute for bedroom", volumeProcess.command, ["beam", "-t", "=bedroom", "mute"]);
volumeProcess.running = false;
root.setVolume(40);
fireDebounce();
want("a level for the TV picked now", volumeProcess.command, ["beam", "-t", "=den", "vol", "40"]);
`))
}

func TestBarDropsAStatusForAnEarlierPick(t *testing.T) {
	runNode(t, barScript(t, `
let applied = 0, failed = []; root.applyStatus = function() { applied++ }; root.statusFailure = function(code) { failed.push(code) };
root.selectTv("bedroom");
statusProcess.running = true;
root.selected = "den";
statusProcess.running = false;
statusExited(0);
want("bedroom's answer isn't den's", applied, 0);
want("asked again", later.length, 1);
later.shift()();
want("for den", statusProcess.command, ["beam", "-t", "=den", "status", "--json"]);
statusErr.text = "beam: /home/x/.config/beam/config.toml:3: invalid TOML settings\n";
statusExited(2);
want("settings rimokon can't read keep the pick", root.selected, "den");
want("and say so", failed, [2]);
later.length = 0;
statusErr.text = "beam: no TV called 'den' (known: bedroom)\n";
statusExited(2);
want("a TV no longer set up: back to the default", root.selected, "");
`))
}

func TestTVNamesShowTheSameEverywhere(t *testing.T) {
	// One way to call a TV: the bar's and the app's are the same function
	app := qmlBlock(t, readSource(t, "apps", "linux", "Service.qml"), "  function tvLabel(", "  ")
	if bar := qmlBlock(t, barService(t), "  function tvLabel(", "  "); bar != app {
		t.Errorf("the bar and the app call TVs differently:\n%s\n%s", bar, app)
	}
	runNode(t, barScript(t, `
want("its name, spaced", root.tvLabel("living_room"), "living room");
want("none", root.tvLabel(""), "");
root.selected = "den";
want("the heading", root.targetLabel, "den");
`))
	// The windows and the panel are headed with it, not with a fixed room
	for _, c := range []struct{ file, snippet string }{
		{"apps/linux/RemoteHeader.qml", "text: remote.speakerMode ? remote.svc.speakerLabel(remote.svc.pickedSpeaker) : remote.svc.targetLabel || "},
		{"apps/linux/CastWindow.qml", "text: win.svc && win.svc.targetLabel ? win.svc.targetLabel : "},
		{".config/omarchy/plugins/eyad.rimokon/Panel.qml", "readonly property string title: media.speakerMode ? media.speakerLabel(media.pickedSpeaker) : media.targetLabel || "},
	} {
		if !strings.Contains(readSource(t, strings.Split(c.file, "/")...), c.snippet) {
			t.Errorf("%s isn't headed with the TV's name (%q)", c.file, c.snippet)
		}
	}
}

// A partial broadcast selection stays the same named rooms even if a saved
// TV is removed or another appears before the user begins playback.
func TestBroadcastUsesConfirmedExactTargets(t *testing.T) {
	src := readSource(t, "apps", "linux", "CastWindow.qml")
	fn := qmlBlock(t, src, "  function castArgs(", "  ")
	runNode(t, fn+`
var broadcasting = true, castTo = ["den", "bedroom"], castableTvs = [{id:"den_2"},{id:"bedroom"}];
if (JSON.stringify(castArgs()) !== JSON.stringify(["--to","=den,=bedroom"])) throw Error("broadcast changed selected rooms");
broadcasting = false;
if (castArgs().length !== 0) throw Error("single TV gained broadcast selector");
`)
}

func TestBarSpeakerOnlyVolumeKeepsItsExactSpeaker(t *testing.T) {
	runNode(t, barScript(t, `
root.tv = {}; root.tvs = []; root.selected = ""; root.sonos = {id:"audio",host:"loopback",volume:20,muted:false};
root.setVolume(30);
root.sonos = {id:"new_audio",host:"loopback",volume:20,muted:false};
fireDebounce();
want("delayed level goes to original speaker", volumeProcess.command, ["beam","-s","=audio","vol","30"]);
root.toggleMute();
want("mute waiting for new speaker", root._pendingVolume, {args:["mute"],target:"",speaker:"new_audio"});
root.sonos = {};
volumeProcess.running = false;
volumeExited(0);
want("accepted mute remains on exact speaker", volumeProcess.command, ["beam","-s","=new_audio","mute"]);
volumeProcess.running = false;
root.setVolume(45); root.toggleMute();
want("no device cannot send a new volume action", volumeProcess.command, ["beam","-s","=new_audio","mute"]);
want("no volume debounce without device", volumeDebounce.running, false);
`))
}

func TestBarRejectedMuteRestoresObservationAndKeepsNewerEdit(t *testing.T) {
	runNode(t, barScript(t, `
root.tv = {id:"den", volume:12, muted:false};
root.toggleMute(); want("optimistic",root.muted,true);
volumeProcess.running = false; volumeExited(1);
want("failed mute returns to observed",root.muted,false);
root.toggleMute();
root.toggleMute();
want("newer unmute waits",root.muted,false);
volumeProcess.running = false; volumeExited(1);
want("old failure preserved queued unmute",volumeProcess.command,["beam","-t","=den","unmute"]);
want("newer value remains displayed",root.muted,false);
`))
}

const barSpeakers = `
const kitchen = { id: "kitchen", kind: "sonos", host: "k" }, office = { id: "office", kind: "heos", host: "o" };
const says = (one, playback) => Object.assign({ reachable: true, volume: 20, muted: false, playback: playback || "", can_play_pause: one.kind === "sonos" }, one);
`

// A speaker picked in the panel, in a home with TVs: what's pressed for the speaker names it, and the
// TV's own shortcuts still name the TV.
func TestBarPicksASpeaker(t *testing.T) {
	runNode(t, barScript(t, barSpeakers+`
root.takeSpeaker({}, [kitchen, office]);
want("on the TV", root.speakerMode, false);
root.setVolume(30);
root.selectSpeaker("kitchen");
want("the level set for den went to den", volumeProcess.command, ["beam", "-t", "=den", "vol", "30"]);
want("status for the speaker", statusProcess.command, ["beam", "-s", "=kitchen", "status", "--json"]);
want("nothing to play yet", [root.canPlay, root.canPause], [false, false]);
volumeProcess.running = statusProcess.running = false;
for (const [playback, play, pause] of [["PLAYING", false, true], ["PAUSED_PLAYBACK", true, false], ["STOPPED", true, false], ["TRANSITIONING", true, true], ["", true, true]]) {
  root.takeSpeaker(says(kitchen, playback), [kitchen, office]);
  want("buttons for " + playback, [root.canPlay, root.canPause], [play, pause]);
}
root.speakerPlay(false);
want("pause names it", actionProcess.command, ["beam", "-s", "=kitchen", "sonos", "pause"]);
actionProcess.running = false;
root.setTvPower(false);
want("the TV's shortcut names the TV", actionProcess.command, ["beam", "-t", "=den", "tv", "off"]);
actionProcess.running = false; actionProcess.command = null;
root.setVolume(35);
root.selectSpeaker("office");
want("the level set for the kitchen went there", volumeProcess.command, ["beam", "-s", "=kitchen", "vol", "35"]);
root.toggleMute();
root.selectTv("den");
want("back on the TV", [root.speakerMode, root.target, root.tv.id], [false, "den", "den"]);
volumeProcess.running = false; volumeExited(0);
want("a mute for the office stays its own", volumeProcess.command, ["beam", "-s", "=office", "mute"]);
root.takeSpeaker(says(office), [kitchen, office]);
root.selectSpeaker("office");
want("a HEOS has no playback here", [root.canPlay, root.canPause], [false, false]);
root.takeSpeaker(says(office), [kitchen, office]);
root.speakerPlay(true);
want("nor a command for it", [root.canPlay, actionProcess.command], [false, null]);
root.tvs.push({ id: "office", kind: "lg" });
want("a TV with its name", [root.speakerLabel("office"), root.speakerLabel("kitchen")], ["office · HEOS", "kitchen"]);
`))
}

// With only speakers the panel is on the first, and never on another in its place.
func TestBarKeepsToASpeakerThatsGone(t *testing.T) {
	runNode(t, barScript(t, barSpeakers+`
root.tv = {}; root.tvs = [];
root.takeSpeaker(says(kitchen), [kitchen, office]);
want("the first there is", [root.pickedSpeaker, root.speakerChosen, root.canControlAudio], ["kitchen", false, true]);
root.refresh(); statusProcess.running = false;
statusErr.text = "beam: no speaker called 'kitchen' (known: office)\n";
statusExited(2);
want("gone", [root.pickedSpeaker, root.speakerGone, root.canControlAudio], ["kitchen", true, false]);
later.shift()();
want("no error is asked for", statusProcess.command, ["beam", "status", "--json"]);
root.takeSpeaker(says(office), [office]);
want("still the kitchen, with nothing to press", [root.pickedSpeaker, root.sonosReachable, root.canControlAudio], ["kitchen", false, false]);
root.setVolume(40); root.toggleMute(); root.speakerPlay(true);
want("nothing ran", [volumeProcess.command, volumeDebounce.running, actionProcess.command], [null, false, null]);
root.takeSpeaker(says(office), [kitchen, office]);
want("back in the settings", [root.speakerGone, root.sonosReachable, root._refreshAgain], [false, false, true]);
root.takeSpeaker({}, []); root.setup = { configured: false }; root.takeSpeaker({}, []);
want("nothing set up any more", root.pickedSpeaker, "");
root.setup = { configured: true };
root.takeSpeaker(says(kitchen), [kitchen]);
root.tv = { id: "den" }; root.tvs = [{ id: "den" }];
root.takeSpeaker({}, [kitchen]);
want("a TV set up takes the place of a speaker nobody picked", root.pickedSpeaker, "");
root.selectSpeaker("kitchen");
root.takeSpeaker(says(kitchen), [kitchen]);
want("and not of one somebody did", root.pickedSpeaker, "kitchen");
statusProcess.running = false; root.refresh(); root.selectTv("den");
let applied = 0; root.applyStatus = function() { applied++ };
statusProcess.running = false; statusExited(0);
want("word of the speaker isn't the TV's", applied, 0);
`))
}

// The bar and the app take the same turns with a speaker, and move to another TV in the same way.
func TestSpeakersAreTheSameEverywhere(t *testing.T) {
	app := readSource(t, "apps", "linux", "Service.qml")
	for _, start := range []string{"  function brandOf(", "  function speakerLabel(", "  function takeSpeaker(", "  function askedSpeaker(", "  function speakerPlay(", "  readonly property var devices: {", "  readonly property var moveTargets:", "  function moveTo(", "  function moveEnded("} {
		if a, b := qmlBlock(t, app, start, "  "), qmlBlock(t, barService(t), start, "  "); a != b {
			t.Errorf("the bar and the app differ:\n%s\n%s", a, b)
		}
	}
}

// Over HDMI-CEC there's often no level to set, only steps, which go one by one. A press that has
// waited over a second for the one before is dropped, and that's said (#760); a TV no longer picked
// gets none.
func TestLateVolumeStepsAreDropped(t *testing.T) {
	for _, c := range []struct{ app, src, exit, pick string }{
		{"the bar", barService(t), "onExited: function(code) {", "selectTv"},
		{"the Linux app", readSource(t, "apps", "linux", "Service.qml"), "function finish(code, failedStart) {", "switchTo"},
	} {
		t.Run(c.app, func(t *testing.T) {
			nudge := strings.TrimSpace(qmlBlock(t, c.src, "  function nudgeVolume(", "  "))
			pick := strings.TrimSpace(qmlBlock(t, c.src, "  function "+c.pick+"(", "  "))
			next := strings.TrimSpace(qmlBlock(t, c.src, "  function nextStep(", "  "))
			exit := qmlBlock(t, c.src[strings.Index(c.src, "id: volumeProcess"):], c.exit, "    ")
			exit = "const ended = " + strings.TrimPrefix(exit, "onExited: ")
			runNode(t, `
let now = 0, ran, said, idle;
const Date = { now() { return now } };
const timer = { restart() {}, stop() {}, running: false };
const command = [], volumeErr = { text: "" }, delayedRefresh = { restart() { idle++ } }, volumeDebounce = timer, errorHold = timer, powerSettle = timer, actionProcess = { running: false };
const volumeProcess = { running: false }, strings = { t(id) { return id } };
const root = { canControlAudio: true, volumeLevel: false, selected: "den", target: "den", pickedSpeaker: "", volumeAccepted: false, _pendingVolume: null, _steps: [], lastError: "",
  apps: [], refresh() {}, clearBarVolume() {}, retargeted() {}, logFailure() {}, rollbackVolume() {}, setVolume() { throw Error("there's no level") },
  holdError(text) { this.lastError = text; said.push(text) },
  runVolume(args) { this.lastError = ""; ran.push(args.join(" ")); this.volumeAccepted = volumeProcess.running = true } };
with (root) {
  `+nudge+"\n"+next+"\n"+pick+"\n"+exit+`
  root.nextStep = nextStep;
  const start = function() { now += 100000; ran = []; said = []; idle = 0; root._steps = []; root.lastError = "" };
  const end = function(code) { volumeProcess.running = false; ended(code || 0, false) };
  const want = function(what, steps, says) {
    if (ran.join() !== steps || said.length !== says) throw Error(what + ": ran " + ran + ", said " + said);
  };

  start(); nudgeVolume(5); nudgeVolume(5); nudgeVolume(5); nudgeVolume(-5);
  want("one at a time", "vol up", 0);
  now += 300; end(); now += 300; end(); now += 300; end(); now += 300; end();
  want("quick steps", "vol up,vol up,vol up,vol down", 0);
  if (idle !== 1) throw Error("refreshed " + idle + " times");

  start(); nudgeVolume(5); nudgeVolume(5); nudgeVolume(5); now += 900; nudgeVolume(-5); now += 200; end();
  want("two waited too long", "vol up,vol down", 1);
  if (root.lastError !== "service.keyLate") throw Error("shows " + root.lastError);
  end();
  want("nothing more", "vol up,vol down", 1);

  start(); nudgeVolume(5); nudgeVolume(5); now += 1500; end();
  want("all too long", "vol up", 1);

  start(); nudgeVolume(5); nudgeVolume(5); volumeErr.text = "the TV said why"; now += 1500; end(1); volumeErr.text = "";
  want("a step that failed", "vol up", 1);
  if (root.lastError !== "the TV said why") throw Error("shows " + root.lastError);

  start(); nudgeVolume(5); nudgeVolume(5); `+c.pick+`("bedroom"); now += 100; end();
  want("another TV", "vol up", 0);

  start(); nudgeVolume(5, true); nudgeVolume(5, true); nudgeVolume(5, true); now += 300; end();
  want("a wheel or a key held down", "vol up", 0);

  let set = [];
  root.setVolume = function(level) { set.push(level) };
  Object.assign(root, { volumeLevel: true, _volume: -1, volume: 0, _reportedVolume: null });
  start(); nudgeVolume(-5); end();
  want("a level the TV didn't say", "vol down", 0);
  if (set.length) throw Error("set to " + set + " from a level nobody said");
  Object.assign(root, { volume: 12, _reportedVolume: 12 });
  start(); nudgeVolume(5); want("a level it said", "", 0);
  if (set.join() !== "17") throw Error("set to " + set);
}
`)
		})
	}
}
