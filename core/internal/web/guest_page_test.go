package web

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGuestPageStopsSendingWhenItsOpenPassEnds(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("BEAM_CONTRACT_STRICT") == "1" {
			t.Fatal("node is required for the guest page contract")
		}
		t.Skip("needs node")
	}
	_, tail, ok := strings.Cut(string(guestPage), "<script>")
	script, _, closed := strings.Cut(tail, "</script>")
	if !ok || !closed {
		t.Fatal("guest page script is missing")
	}
	// Drive the shipped page with the smallest DOM and fetch stand-in: it is already
	// open, a poll gets an expiry/revoke refusal, then a tap and a queued poll arrive.
	const before = `
const elements = {message:{},tv:{},volume:{}};
const buttons = [{dataset:{key:'up'},disabled:false,addEventListener(_,fn){this.click=fn}},
 {dataset:{step:'up'},disabled:false,addEventListener(_,fn){this.click=fn}},
 {dataset:{mute:'false'},disabled:false,addEventListener(_,fn){this.click=fn}}];
const document={querySelectorAll(){return buttons},getElementById(id){return elements[id]},querySelector(name){return name.includes('step')?buttons[1]:buttons[2]}};
let requests=[], poll, stopped=false;
const setInterval=(fn)=>{poll=fn;return 1}, clearInterval=()=>{stopped=true};
const fetch=async(path,options)=>{
 requests.push({path,body:JSON.parse(options.body)});
 if(requests.length===1)return {status:200,json:async()=>({ok:true,data:{tv:'living',volume:12,max_volume:40,expires:'2030-01-01T00:00:00Z'}})};
 return {status:403};
};
`
	const after = `
(async()=>{
 await new Promise(setImmediate);
 await poll();
 await buttons[0].click();
 await poll();
 if(requests.length!==2||!requests.every(r=>r.path==='/guest/api/status')||!stopped||!buttons.every(b=>b.disabled)||elements.message.textContent!=='This guest pass has ended.')process.exit(1);
})().catch(()=>process.exit(1));
`
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, node, "-e", before+script+after)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + filepath.Dir(node) + ":/usr/bin:/bin", "XDG_CONFIG_HOME=" + home, "XDG_STATE_HOME=" + home, "BEAM_NO_DISCOVERY=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("guest page expiry contract: %v: %s", err, out)
	}
}
