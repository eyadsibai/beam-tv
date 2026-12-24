//go:build linux || darwin

package lg

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// MoonlightInstallState records the staging and package-manager effects of the
// contract tests' mock SSH transport. Independently of SSH, SSAP shares the TV's
// installed-app list, so a successful install becomes visible there.
type MoonlightInstallState struct {
	Uploads     int
	Installs    int
	StagedBytes int
	UploadedSHA string
	Cleanups    int
}

const simMoonlightID = "com.limelight.webos"

var simMoonlightDir = regexp.MustCompile(`/media/developer/temp/rimokon-[0-9a-f]{32}`)

func (s *Sim) devmodeSSH(w http.ResponseWriter, r *http.Request, _ string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024+1))
	if err != nil || len(body) > 16*1024*1024 {
		http.Error(w, "invalid upload", 400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.more.devInstallMode == "unavailable" || s.st.Power == off {
		http.Error(w, "connection refused", 503)
		return
	}
	if s.st.MoonlightInstall == nil {
		s.st.MoonlightInstall = &MoonlightInstallState{}
	}
	state := s.st.MoonlightInstall
	command := r.Header.Get("X-SSH-Command")
	dir := simMoonlightDir.FindString(command)
	switch {
	case command == `/usr/bin/luna-send-pub -n 1 luna://com.webos.applicationManager/dev/listApps '{"subscribe":false}'`:
		w.Header().Set("Content-Type", "application/json")
		if s.more.devInstallMode == "oversized-list" {
			json.NewEncoder(w).Encode(map[string]any{"returnValue": true, "apps": []any{}, "padding": strings.Repeat("x", 4*1024*1024)})
			return
		}
		apps := []map[string]string{}
		if s.opts.Moonlight {
			apps = append(apps, map[string]string{"id": simMoonlightID})
		}
		json.NewEncoder(w).Encode(map[string]any{"returnValue": true, "apps": apps})
	case dir != "" && command == "mkdir -p /media/developer/temp && mkdir -m 755 "+dir+" && cat > "+dir+"/moonlight.ipk && chmod 644 "+dir+"/moonlight.ipk":
		state.Uploads++
		state.StagedBytes = len(body)
		state.UploadedSHA = fmt.Sprintf("%x", sha256.Sum256(body))
		if s.more.devInstallMode == "upload-drop" {
			panic(http.ErrAbortHandler)
		}
	case dir != "" && command == "rm -rf "+dir:
		state.Cleanups++
		state.StagedBytes = 0
	case dir != "" && command == fmt.Sprintf(`/usr/bin/luna-send-pub -i luna://com.webos.appInstallService/dev/install '{"id":"%s","ipkUrl":"%s/moonlight.ipk","subscribe":true}'`, simMoonlightID, dir):
		if state.StagedBytes == 0 {
			http.Error(w, "no staged package", 400)
			return
		}
		state.Installs++
		if s.more.devInstallMode == "refused" {
			io.WriteString(w, "{\"returnValue\":true,\"details\":{\"state\":\"FAILED_INSTALL\"}}\n")
			return
		}
		if s.more.devInstallMode == "hang" {
			w.Header().Set("X-SSH-Hang", "1")
			io.WriteString(w, "{\"returnValue\":true,\"details\":{\"state\":\"installing\"}}\n")
			return
		}
		if s.more.devInstallMode == "drop" {
			panic(http.ErrAbortHandler)
		}
		s.opts.Moonlight = true
		if s.more.devInstallMode == "committed-drop" {
			panic(http.ErrAbortHandler)
		}
		io.WriteString(w, "{\"returnValue\":true,\"details\":{\"state\":\"installing\"}}\n")
		io.WriteString(w, "{\"returnValue\":true,\"details\":{\"state\":\"installed\"}}\n")
	default:
		http.Error(w, "unexpected Developer Mode command: "+strings.SplitN(command, " ", 2)[0], 400)
	}
}
