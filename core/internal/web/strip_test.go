package web

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
)

func TestPhoneStripSelectsTheExactSpeakerAndRejectsOldButtons(t *testing.T) {
	_, b := newFake(t)
	var commands []string
	b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
		if args[0] == "cast" {
			return true, `{"state":"playing","title":"unrelated"}`
		}
		if args[1] == "present" {
			return true, "{}"
		}
		if args[1] == "status" {
			return true, `{"speaker":{"id":"study"},"contextual":{"mode":"speaker","route":"speaker","target":"study","controls":[{"action":"pause","enabled":true}]}}`
		}
		commands = append(commands, strings.Join(args, " "))
		return true, ""
	}
	report := b.status()
	strip, ok := report["contextual"].(remotecontrol.Strip)
	if !ok || strip.Source == "" || strip.Sequence == 0 {
		t.Fatalf("missing source stamp: %v", report["contextual"])
	}
	req := object{"cmd": "pause", "source": strip.Source}
	if res, err := b.media(object{"cmd": "play", "source": strip.Source}); err == nil && res.ok {
		t.Error("unavailable play was accepted")
	}
	if a, err := b.media(req); err != nil || !a.ok {
		t.Fatalf("pause %+v %v", a, err)
	}
	b.forgetTV()
	if res, err := b.media(req); err == nil && res.ok {
		t.Fatal("a previous speaker's control was accepted")
	}
	if strings.Join(commands, ";") != "beam -s =study sonos pause" {
		t.Fatalf("commands %v", commands)
	}
}

func TestPhoneStripIgnoresTheEarlierPoll(t *testing.T) {
	_, b := newFake(t)
	asked, release := make(chan struct{}), make(chan struct{})
	first := true
	b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
		if args[0] == "cast" || args[1] != "status" {
			return false, ""
		}
		if first {
			first = false
			close(asked)
			<-release
			return true, `{"tv":{"id":"old","backend":"lg","app":"youtube.leanback.v4"}}`
		}
		return true, `{"tv":{"id":"room","backend":"lg","app":"com.webos.app.hdmi2"}}`
	}
	got := make(chan object, 1)
	go func() { got <- b.status() }()
	<-asked
	b.forgetTV()
	b.status()
	close(release)
	late := <-got
	if word(late["tv"].(object), "id") != "old" || late["contextual"] != nil || late["superseded"] != true || b.id != "room" || word(b.last["tv"].(object), "id") != "room" {
		t.Error("late report selected the previous room")
	}
}

func TestPhoneStripRejectsAnInputMenuFromAnotherSource(t *testing.T) {
	f, b := newFake(t)
	f.apps = "[]"
	b.run1 = func(a []string, d time.Duration, input string) (bool, string) {
		if a[len(a)-2] == "input" && a[len(a)-1] == "--json" {
			return true, "[]"
		}
		return f.run(a, d, input)
	}
	f.status = `{"tv":{"id":"room","backend":"lg","app":"com.webos.app.hdmi2"},"contextual":{"mode":"hdmi","target":"room","route":"tv","controls":[{"action":"inputs","enabled":true}]}}`
	b.status()
	if actions["inputs"] == nil {
		t.Fatal("no input list")
	}
	got := b.status()["contextual"].(remotecontrol.Strip)
	req := object{"source": got.Source}
	if a, err := actions["inputs"](b, req); err != nil || !a.ok {
		t.Fatalf("input list: %+v %v", a, err)
	}
	for _, invalid := range []any{"-h", "../../bedroom", true, ""} {
		req["id"] = invalid
		if _, err := b.inputs(req); err == nil {
			t.Errorf("accepted invalid input %v", invalid)
		}
	}
	req["id"] = "HDMI_2"
	if a, err := b.inputs(req); err != nil || !a.ok {
		t.Fatalf("selection: %+v %v", a, err)
	}
	f.mu.Lock()
	last := ""
	for _, cmd := range f.ran {
		if strings.Contains(cmd, " --exact ") {
			last = cmd
		}
	}
	f.mu.Unlock()
	if last != "beam -t =room tv input --exact HDMI_2" {
		t.Errorf("input selected with %q", last)
	}
	b.forgetTV()
	req["id"] = "HDMI_1"
	if _, err := actions["inputs"](b, req); err == nil {
		t.Error("switched another room's input")
	}
}

func TestPhoneStripRebuildsOnlyWhenItsButtonsChange(t *testing.T) {
	html := pageText(t)
	if !strings.Contains(html, `id="playback"`) || !strings.Contains(pageSection(t, html, "function render(s)", "async function poll"), `rebuild("playback"`) {
		t.Fatal("no contextual playback row")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs Node for the phone page")
	}
	const journey = `
const assert=require("assert").strict;
let reply, state, canType, canTvSearch, active, busy, calls=[], textFocused=false;
const demo=false;
const elements={}, $=id=>elements[id]??=Object.assign(mock(),{id});
function mock(){return {children:[],dataset:{},style:{},classList:{toggle(){}},querySelector:()=>mock(),querySelectorAll:()=>[],append(){},setAttribute(k,v){this[k]=v},toggleAttribute(){},addEventListener(k,f){this[k]=f},replaceChildren(...kids){this.children=kids},focus(){textFocused=true}}}
const document={createElement:mock,createElementNS:mock,querySelector:mock};
const showAbilities=()=>{},act=(...args)=>{calls.push(args);return reply},toast=()=>{};
const show=(mode,actions,serial=1)=> render({...(mode==="speaker" ? {speaker:{id:"room",reachable:true}} : {tv:{backend:"lg",id:"room"}}), contextual:{mode,target:"room",sequence:serial,source:"room"+serial,controls:actions.map(action=>({action,enabled:true}))}});
const row=$("playback");
render({tv:{id:"room",paired:false,reachable:false}});
assert.equal($("tv-state").textContent,"Not paired: run rimokon pair");
assert($("next").hidden,"a TV with no schedule says what's next");
render({tv:{id:"room",schedule:{at:new Date().toISOString(),command:"off"}},speaker:{id:"arc",schedule:{at:new Date().toISOString(),command:"mute"}},tvs:[{id:"room"}]});
assert($("next").textContent.startsWith("Next: turn off") && !$("next").hidden);
render({speaker:{id:"arc",reachable:true,schedule:{at:new Date().toISOString(),command:"mute"}}});
assert($("next").textContent.startsWith("Next: mute"),"the speaker's own");
render({tv:{id:"room",paired:false},error:"try setup"});
assert.equal($("tv-state").textContent,"try setup");
render({speaker:{id:"room",volume:16,reachable:true}});
assert.equal($("vol").textContent,"16");
assert(!$("audio").hidden,"a new phone lost its only speaker during a scene");
assert($("ring").hidden && row.hidden);
show("basic",[]);
assert.deepEqual(row.children.map(k=>k.dataset.media),["rew","play","pause","ff"]);
const basic=row.children[0];show("basic",[]);assert.equal(row.children[0],basic);
show("youtube",["search_youtube"],2);
assert(row.children.some(k=>k.textContent==="Search YouTube"));
row.children.find(k=>k.textContent==="Search YouTube").click();assert(textFocused);
show("hdmi",["inputs"],3);assert(row.children.some(k=>k.textContent==="Inputs"));
show("youtube",["search_youtube"],2);assert(row.children.some(k=>k.textContent==="Inputs"));
const inputs=row.children[4];
render({tv:{...state.tv,volume:31},keep_source:"room3"});
assert.equal($("vol").textContent,"31");
assert.equal(row.children[4],inputs,"level update dropped Inputs");
render({superseded:true, tv:{id:"previous room"}});
assert.equal(state.tv.id,"room","older poll changed room");
render({tv:{...state.tv,app:"different"},cast:{state:"playing",title:"Movie"}});
assert.equal($("now-title").textContent,"Movie");
assert.equal(row.children.length,4,"Inputs survived the change of source");
show("speaker",["volume_up","volume_down","mute","pause"],4);
assert.deepEqual(row.children.map(k=>k.dataset.media),["pause"]);
assert.equal(calls.length,0);
show("speaker",["volume_up"],5);assert(row.hidden);
show("basic",[],6);assert(!row.hidden);assert.equal(row.children.length,4);
// Reuse the name in two rooms. The button must follow the TV even if
// both its name and service are the same. Explain an app-only result after the tap.
const family={name:"family",service:"Netflix",app_only:true};
for (const id of ["living","den"]){
 render({tv:{id,backend:"samsung"},shows:[family,{...family,name:"quiet_evening"}]});
 assert.deepEqual($("shows").children.map(b=>b.textContent.split(" · ")[0]),["family","quiet evening"]);
 const btn=$("shows").children[0];
 assert.equal(btn.textContent, "family", "app-only explanations belong to the reply, not every button");
 btn.click();
 assert(btn.disabled,"a second tap would open it again");
 assert.deepEqual(calls.pop(),["show",{tv:id,name:"family"}]);
}
render({tv:{id:"other"}});
assert($("shows").hidden && !$("shows").children.length);
// Switching to a fresh server starts its sequence again at one.
render({tv:{id:"new"},contextual:{instance:"new-server",mode:"hdmi",source:"new",sequence:1,controls:[{action:"inputs",enabled:true}]}});
assert(row.children.some(k=>k.textContent==="Inputs"));
// An input list that comes after another TV was picked isn't shown; one in time is.
const listed=(late,then)=>{let answer;reply=new Promise(r=>answer=r);row.children.find(k=>k.textContent==="Inputs").click();if(late)switches++;answer({data:[{id:"HDMI_1",label:"PC"}]});setImmediate(()=>then($("inputs").hidden))};
listed(true,hidden=>{assert(hidden,"the menu of the TV before was shown");listed(false,hidden=>{assert(!hidden,"no input list");console.log("done")})});
`
	code := pageSection(t, html, "function nextText(", "// ---- end of what's next") + pageSection(t, html, "function el(", "async function poll")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-e", journey[:strings.Index(journey, "const show=")]+code+journey[strings.Index(journey, "const show="):])
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=" + cmd.Dir, "PATH=" + filepath.Dir(node)}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "done\n" {
		t.Fatalf("phone page: %v %s", err, out)
	}
}

func TestPhoneStripStaleSpeakerLevelsNeverFollowTheDefault(t *testing.T) {
	_, b := newFake(t)
	var ran []string
	b.run1 = func(a []string, _ time.Duration, _ string) (bool, string) {
		if a[0] == "cast" {
			return false, ""
		}
		if a[1] == "status" {
			return true, `{"speaker":{"id":"loft"},"contextual":{"mode":"speaker","route":"speaker","target":"loft","controls":[{"action":"volume_up","enabled":true}]}}`
		}
		if a[1] == "apps" {
			return false, ""
		}
		if a[1] == "present" {
			return true, "{}"
		}
		ran = append(ran, strings.Join(a, " "))
		return true, ""
	}
	stamp := b.status()["contextual"].(remotecontrol.Strip).Source
	for _, req := range []object{{"mute": true, "source": stamp}, {"step": "down", "source": stamp}, {"step": "up", "source": "old"}} {
		if a, err := b.volume(req); err == nil && a.ok {
			t.Errorf("offered the wrong volume step %v", req)
		}
	}
	if a, err := b.volume(object{"step": "up", "source": stamp}); err != nil || !a.ok {
		t.Fatalf("pinned level %+v %v", a, err)
	}
	if strings.Join(ran, ";") != "beam -s =loft vol up" {
		t.Fatalf("ran %v", ran)
	}
}

func TestPhoneStripRejectsOldResponsesWhenChangingApp(t *testing.T) {
	_, b := newFake(t)
	const old = `{"tv":{"id":"living","backend":"lg","app":"com.webos.app.hdmi1"},"contextual":{"mode":"hdmi","target":"living","route":"tv","controls":[{"action":"inputs","enabled":true}]}}`
	b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
		if args[1] == "status" {
			return true, old
		}
		return false, ""
	}
	report := b.status()
	req := object{"source": report["contextual"].(remotecontrol.Strip).Source}
	b.mu.Lock()
	b.apps = []button{{ID: "news", Label: "News"}}
	b.mu.Unlock()
	b.app(object{"app": "news"})
	if _, err := b.inputs(req); err == nil {
		t.Fatal("an old HDMI menu is still active after launching an app")
	}
}

func TestPhoneStripCanRouteNoLateMedia(t *testing.T) {
	f, b := newFake(t)
	f.status = `{"speaker":{"id":"loft"},"contextual":{"mode":"speaker","route":"speaker","target":"loft","controls":[{"action":"play","enabled":true}]}}`
	source := b.status()["contextual"].(remotecontrol.Strip).Source
	if a, err := b.media(object{"cmd": "play", "source": source, "at": ago(5 * time.Second)}); err != nil || a.ok || a.msg != silent {
		t.Fatalf("expired press = %+v %v", a, err)
	}
}

func TestPhoneStripKeepsTheNextLevelStepWhileRefreshing(t *testing.T) {
	f, b := newFake(t)
	f.status = `{"speaker":{"id":"study"},"contextual":{"mode":"speaker","route":"speaker","target":"study","controls":[{"action":"volume_up","enabled":true}]}}`
	stamp := b.status()["contextual"].(remotecontrol.Strip).Source
	for range 2 {
		if a, err := b.volume(object{"step": "up", "source": stamp}); err != nil || !a.ok {
			t.Fatalf("lost valid volume repeat %+v, %v", a, err)
		}
	}
	if n := strings.Count(strings.Join(f.ran, ";"), "beam -s =study vol up"); n != 2 {
		t.Errorf("each step must send its own volume request. Commands: %v", f.ran)
	}
}

func TestPhoneStripRefreshesAfterSourceKeysAndRefusals(t *testing.T) {
	html := pageText(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs Node for the phone page")
	}
	const setup = `
const assert=require("assert").strict;
const demo=false,demoEnded=false;
const document={addEventListener:(name,f)=>document[name]=f};
let state=null, busy=false, switching=false, view=0, polls=0, unblock;
const $=()=>({addEventListener(){}}), buzz=()=>{}, heardAt=()=>{}, toast=()=>{}, inTurn=async()=>({ok:true});
const render=()=>{polls++};
const fetch=async(url)=>({headers:{get:()=>null},json:async()=>{
  if (url==="/api/inputs") return {ok:false,error:"the TV input changed; try again"};
  if(unblock) await new Promise(resolve=>unblock=resolve);
  return {ok:true,data:{}};
}});
`
	const exercise = `
(async()=>{
  const settle=()=>new Promise(resolve=>setImmediate(resolve));
  for (const key of ["ok","back","home","menu"]) {
    const before=polls;
    document.click({target:{closest:()=>({dataset:{key}})}});
    await settle();
    assert.equal(polls,before+1,key+" left controls stale");
  }
  await api("inputs",{source:"old"});
  await settle();
  assert.equal(polls,5,"refusal did not refresh the source");
  unblock=true;
  const beforeKey=poll();
  await settle();
  document.click({target:{closest:()=>({dataset:{key:"home"}})}});
  await settle();
  const release=unblock;unblock=null;release();await beforeKey;await settle();
  assert.equal(polls,6,"poll in flight swallowed the key refresh or rendered its outdated result");
})().catch(e=>{console.error(e);process.exitCode=1});
`
	code := setup + pageSection(t, html, "async function api(", "// An error in this page") + pageSection(t, html, "async function poll()", `$("power").addEventListener`) + exercise
	cmd := exec.CommandContext(t.Context(), node, "-e", code)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=" + cmd.Dir, "PATH=" + filepath.Dir(node)}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("phone refresh: %v %s", err, out)
	}
}
