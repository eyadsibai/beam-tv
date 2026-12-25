//go:build linux || darwin

package frontend

import (
	"strings"
	"testing"
)

// Run the shipped QML's typing functions and pipe handlers in a JS context
// with a recorder in place of the pipe. No commands are sent to any device.
func TestRemoteTypingPipeRecovery(t *testing.T) {
	source := readLinkSource(t, append(append([]string{}, linkServicePath[:len(linkServicePath)-1]...), "RemoteWindow.qml")...)
	typing := readLinkSource(t, append(append([]string{}, linkServicePath[:len(linkServicePath)-1]...), "RemoteTyping.qml")...)
	child := readLinkSource(t, append(append([]string{}, linkServicePath[:len(linkServicePath)-1]...), "RemotePipe.qml")...)
	youtube := readLinkSource(t, append(append([]string{}, linkServicePath[:len(linkServicePath)-1]...), "RemoteYouTube.qml")...)
	block := func(text, start, end string) string {
		t.Helper()
		at := strings.Index(text, start)
		if at < 0 {
			t.Fatalf("missing QML block %s", start)
		}
		text = text[at:]
		at = strings.Index(text, end)
		if at < 0 {
			t.Fatalf("missing end of QML block %s", start)
		}
		return text[:at+len(end)]
	}
	tab := readLinkSource(t, append(append([]string{}, linkServicePath[:len(linkServicePath)-1]...), "RemoteTab.qml")...)
	field := block(tab, "    id: typeBox", "\n  }")
	var functions strings.Builder
	// Include the implementation functions, not equivalents in the fixture.
	for _, name := range []string{"send", "playLink", "rebind", "endHold", "hearPlaying"} {
		functions.WriteString(block(source, "  function "+name+"(", "\n  }") + "\n")
	}
	for _, name := range []string{"hear", "sendTyping", "syncText", "invalidateTyping", "startFreshTyping", "fieldCleared", "pipeEnded", "changeTv"} {
		functions.WriteString(block(typing, "  function "+name+"(", "\n  }") + "\n")
	}
	functions.WriteString(block(child, "  function startOver(", "\n  }") + "\n")
	functions.WriteString(block(youtube, "  function searchOnTv(", "\n  }") + "\n")
	canSearch := block(youtube, "readonly property bool canSearchOnTv: ", "\n")
	functions.WriteString("Object.defineProperty(globalThis, \"canSearchOnTv\", {get: () => (" +
		strings.TrimSpace(strings.TrimPrefix(canSearch, "readonly property bool canSearchOnTv: ")) + ")});\n")
	functions.WriteString("var read = " + strings.TrimPrefix(block(child, "onRead: function(line)", "\n    }"), "onRead: ") + "\n")
	functions.WriteString("var exited = " + strings.TrimPrefix(block(child, "onExited: function(code)", "\n  }"), "onExited: ") + "\n")
	change := strings.TrimSuffix(strings.TrimPrefix(block(child, "onRunningChanged:", "\n  onExited:"), "onRunningChanged:"), "\n  onExited:")
	functions.WriteString("function runningChanged() {" + change + "}\n")
	functions.WriteString("function acceptText() " + strings.TrimPrefix(block(field, "onAccepted: {", "\n    }"), "onAccepted: ") + "\n")
	functions.WriteString("var textKey = " + strings.TrimPrefix(block(field, "Keys.onPressed: function(event)", "\n    }"), "Keys.onPressed: ") + "\n")
	const mock = `
var win = globalThis, typing = globalThis, remote = globalThis, youtube = globalThis, connected = false, visible = true, live = true, rebinding = false, everConnected = false, notPaired = false;
var tvKeyboard = false, tvGrid = "", tvInfo = true, gridLeft = 0, gridError = "";
var error = "", keyError = "", pipeErrors = "", playing = null, restarting = false;
var backspaceDeletes = false, sentText = "", typingUncertain = false, typingSent = false;
var pendingX = 0, pendingY = 0, padOn = false, pad = {primed: false, travelled: 0}, lit = "", paused = false, seekPreview = -1, waking = false, wakeDecided = false;
var wakeGiveUp = {stop() {}}, pressing = null; // no key held
var power = "", tvOff = false, screenOff = false, lines = [], draft = "", played = [];
var Qt = {Key_Escape: 1};
var pipe = {running: false, forTarget:"den", write(line) { lines.push(line.trimEnd()); }};
var command = ["beam", "tv", "pipe"], svc = {target:"den", canControlTV: true, observed:[], applyTvVolume(level, muted) {this.observed.push([this.target,level,muted]);}, beam(args) {return ["beam", "-t", "den"].concat(args);}, clearBarVolume() {}, logFailure() {}}, strings = {t(x) {return x;}};
var reconnect = {restart() {}, stop() {}}, autoWake = () => {}, leaveTextBox = () => {};
var typeBox = {get text() {return draft;}, set text(v) { if (draft !== v) { draft = v; syncText(v); } }, forceActiveFocus() {}};
var child = pipe, box = typeBox; pipe.startOver = startOver;
for (const name of ["connected", "rebinding"]) Object.defineProperty(pipe, name, {get: () => globalThis[name], set: v => { globalThis[name] = v; }});
Object.defineProperties(globalThis, {
  running: {get: () => pipe.running}, text: {get: () => draft, set: v => {typeBox.text = v;}},
  typed: {get: () => draft.trim()}, typedIsLink: {get: () => /^https?:\/\/\S+$/i.test(draft.trim())},
  typingToGrid: {get: () => tvGrid !== "" && !tvKeyboard},
});
var playLinkText = (link, add) => { played.push({link, add}); };
var searchYouTube = () => { throw new Error("unexpected search"); };
var searched = [], searchesOnTv = false, ytFailed = false, ytStatus = "", ytTv = {}, procs = [];
var ytStatusClear = {restart() {}, stop() {}}, closeYouTube = () => {};
var restartProc = (proc, cmd, input) => { procs.push({cmd, input}); };
function searchHere() { searchYouTube = q => { searched.push(q); }; }
function start() { pipe.running = true; runningChanged(); }
function report(m) { read(JSON.stringify(m)); }
function ready(keyboard = true) { report({ready:true,keyboard}); }
function stop() { pipe.running = false; runningChanged(); exited(1); }
function edit(v) { typeBox.text = v; }
function check(ok, why) { if (!ok) throw new Error(why + ": " + JSON.stringify({lines,draft,sentText,typingSent,typingUncertain})); }
function writes(...want) { check(JSON.stringify(lines) === JSON.stringify(want), "wrong writes"); }
function fresh() { startFreshTyping(); }
`
	cases := []struct{ name, code string }{
		{"queued edit lost and fresh start", `
start(); ready(); edit("a"); edit("ab"); writes("text a", "text b");
stop(); check(typingUncertain && draft === "ab" && sentText === "", "lost edit must invalidate baseline and keep draft");
edit("abc"); edit("a"); writes("text a", "text b");
fresh(); check(draft === "a" && typingUncertain, "fresh while disconnected must do nothing");
start(); edit("ax"); ready(false); report({keyboard:true}); edit("axy");
acceptText(); check(draft === "axy" && typingUncertain, "reconnect or accepting cannot replay or discard draft");
textKey({key:Qt.Key_Escape}); check(draft === "axy" && typingUncertain, "Escape must leave the draft available");
writes("text a", "text b");
fresh(); check(draft === "" && !typingUncertain && sentText === "", "explicit fresh start after user checks TV");
edit("d"); edit("de"); edit("d"); writes("text a", "text b", "text d", "text e", "del 1");`},
		{"lost final deletion", `
start(); ready(); edit("ab"); edit(""); writes("text ab", "del 2");
stop(); check(typingUncertain && draft === "", "even an empty baseline can have a lost deletion");
start(); ready(); edit("x"); writes("text ab", "del 2");`},
		{"edit while pipe is starting", `
start(); edit("draft"); writes(); check(!typingUncertain && draft === "draft", "a draft typed before ready waits, unfrozen");
ready(); writes("text draft"); check(sentText === "draft", "ready sends the waiting draft");
edit("draft text"); writes("text draft", "text  text");`},
		{"edit while a quiet pipe reconnects", `
start(); edit("a"); stop(); check(!typingUncertain && draft === "a", "nothing sent: losing the pipe keeps typing live");
start(); edit("ab"); ready(); writes("text ab");
start(); ready(); edit("https://example.invalid/video"); writes("text ab", "del 2");`},
		{"Enter empties the field", `
start(); ready(); edit("ab"); acceptText(); writes("text ab", "enter");
check(!typingSent && sentText === "" && draft === "", "Enter leaves the TV field empty");
stop(); check(!typingUncertain, "a later restart, such as on wake, must not pause typing");
start(); ready(); edit("c"); writes("text ab", "enter", "text c");`},
		{"desktop search empties the field", `
searchHere(); start(); ready(false); edit("cats"); acceptText();
check(searched.length === 1 && searched[0] === "cats" && !typingSent && sentText === "", "search leaves nothing to take back");
stop(); check(!typingUncertain, "a later restart must not pause typing");`},
		{"link play empties the field", `
start(); ready(); edit("x"); edit("https://example.invalid/video"); acceptText(); writes("text x", "del 1");
check(played.length === 1 && !typingSent && sentText === "" && draft === "", "a played link leaves the field empty");
stop(); check(!typingUncertain, "a later restart must not pause typing");`},
		{"search on TV empties the field", `
searchesOnTv = true; start(); ready(false); edit("cats"); searchOnTv();
check(procs.length === 1 && procs[0].input === "cats" && !typingSent && sentText === "" && draft === "", "search on TV leaves the field empty");
stop(); check(!typingUncertain, "a later restart must not pause typing");`},
		{"paused typing still searches on the desktop", `
searchHere(); start(); ready(false); edit("ab"); stop(); start(); ready(false); edit("abc");
check(typingUncertain, "lost edit pauses typing"); acceptText();
check(searched.length === 1 && searched[0] === "abc" && typingUncertain, "desktop search never types on the TV, so it runs; typing stays paused");
report({keyboard:true}); edit("q"); acceptText(); writes("text ab");
check(draft === "q" && typingUncertain, "Enter into the TV's keyboard stays blocked while paused");`},
		{"running false before exit", `
start(); ready(); edit("a"); pipe.running = false; runningChanged();
check(typingUncertain && draft === "a", "invalidate immediately when process stops running");
edit("ab"); writes("text a"); exited(1); start(); ready(); edit("abc"); writes("text a");`},
		{"disconnect during a replacement", `
start(); ready(); edit("abc");
const pipeWrite = pipe.write;
pipe.write = line => { pipeWrite(line); if (line.startsWith("del ")) { stop(); start(); ready(); } };
edit("ax");
writes("text abc", "del 2"); check(typingUncertain && sentText === "" && draft === "ax", "replacement must not cross pipe sessions");`},
		{"disconnect during the only write", `
start(); ready();
const pipeWrite = pipe.write;
pipe.write = line => { pipeWrite(line); stop(); start(); ready(); };
edit("a"); writes("text a");
check(typingUncertain && sentText === "" && draft === "a", "write must not restore a baseline after disconnect");`},
		{"link paste with uncertain baseline", `
start(); ready(); edit("ab"); stop(); start(); ready();
edit("https://example.invalid/video"); check(typingUncertain, "link paste cannot resolve uncertainty");
writes("text ab"); acceptText();
check(played.length === 1 && played[0].link === "https://example.invalid/video" && draft === "" && typingUncertain, "explicit link play should remain available without resetting the baseline");
edit("a"); writes("text ab");`},
		{"connected grid typing and link paste", `
start(); ready(false); report({grid:"Plex"}); edit("abc"); report({grid_left:2}); edit("abd");
writes("text abc", "del 1", "text d");
edit("https://example.invalid/video"); writes("text abc", "del 1", "text d", "del 3");
edit("ab"); writes("text abc", "del 1", "text d", "del 3", "text ab");
stop(); start(); ready(false); report({grid:"Plex",grid_left:0}); report({keyboard:true});
edit("a"); check(typingUncertain && draft === "a", "grid/focus update must not resolve uncertainty");
writes("text abc", "del 1", "text d", "del 3", "text ab");`},
		{"old pipe cannot rebind to a new room", `
start(); ready(); edit("abc"); writes("text abc");
svc.target = "bedroom"; rebind();
// The old child can report after a stop is requested, before its exited signal.
pipe.running = true; report({ready:true,keyboard:true,volume:42,muted:true});
check(!connected && rebinding && svc.observed.length === 0, "old room report made new room ready or changed its volume");
pipe.running = false; exited(0); start(); ready(); report({volume:23,muted:false});
check(connected && JSON.stringify(svc.observed) === JSON.stringify([["bedroom",23,false]]), "new room report lost");
`},
		{"retarget clears baseline without editing old room", `
start(); ready(); edit("abc"); writes("text abc");
rebind(); check(draft === "" && sentText === "" && !typingUncertain && !typingSent, "explicit room switch clears old baseline");
writes("text abc"); exited(0); start(); ready(); edit("new");
writes("text abc","text new");`},
		{"untouched connection loss", `
start(); ready(); stop(); check(!typingUncertain, "nothing was sent, so no uncertainty");
start(); ready(); edit("a"); writes("text a");`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node(t, "", "-e", noFetch+"\n"+mock+functions.String()+tc.code)
		})
	}
}
