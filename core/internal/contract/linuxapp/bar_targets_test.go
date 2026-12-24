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
const volumeDebounce = timer(), powerSettle = timer(), screenSettle = timer(), statusClear = timer(), errorHold = timer(), delayedRefresh = timer();
const actionProcess = { running: false, command: null }, volumeProcess = { running: false, command: null };
const statusProcess = { running: false, command: null, forSelected: "", exited: false };
const volumeErr = { text: "" }, statusErr = { text: "" };
const root = { loaded: true, missingCli: false, migrationPending: false, selected: "", tv: { id: "den" }, sonos: {}, tvs: [{ id: "den", kind: "lg", default: true }, { id: "bedroom", kind: "lg", default: false }],
  _volume: -1, _muted: -1, _tvPower: -1, _screenActive: -1, sleepEnd: 0, lastError: "", heldError: "", actionStatus: "", runningLabel: "", actionKind: "",
  _refreshAgain: false, _volumeFor: "", _volumeSpeakerFor: "", _pendingVolume: null, _pendingSteps: 0, _stepsFor: "", speakerBrand: "Sonos",
  logFailure() {}, log() {}, statusFailure() {}, applyStatus() {} };
`)
	for _, name := range []string{"tvReachable", "canControlTV", "standaloneSpeaker", "canControlAudio", "sonosMuted", "hasSonos", "muted", "target", "defaultTv", "canMakeDefault", "targetLabel"} {
		m := regexp.MustCompile(`(?m)^  readonly property \S+ ` + name + `: (.*)$`).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("no binding %s", name)
		}
		b.WriteString("Object.defineProperty(root, " + `"` + name + `"` + ", { get() { with (root) { return (" + m[1] + ") } } });\n")
	}
	b.WriteString("with (root) {\n")
	for _, name := range []string{"targetedFor", "targeted", "tvLabel", "selectTv", "makeDefault", "refresh", "run", "setTvPower", "setVolume", "toggleMute", "runVolume", "rollbackVolume", "holdError"} {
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
		{"apps/linux/RemoteWindow.qml", "text: win.svc.targetLabel || "},
		{"apps/linux/CastWindow.qml", "text: win.svc && win.svc.targetLabel ? win.svc.targetLabel : "},
		{".config/omarchy/plugins/eyad.rimokon/Panel.qml", "readonly property string title: media.targetLabel || "},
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
