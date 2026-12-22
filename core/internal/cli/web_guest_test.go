package cli

import (
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/web"
)

func TestGuestOwnerCommandNeverSendsAdministratorToken(t *testing.T) {
	sandbox(t, "")
	token, err := web.LoadToken(false)
	if err != nil {
		t.Fatal(err)
	}
	admin := token.Get()
	var posts atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error("could not read owner request")
		}
		// Even a wrong process listening locally cannot learn the admin token
		// from an owner command. The request must carry only its HMAC proof.
		if strings.Contains(r.URL.String(), admin) || strings.Contains(string(raw), admin) {
			t.Error("owner request exposed the administrator credential")
		}
		for _, values := range r.Header {
			for _, value := range values {
				if strings.Contains(value, admin) {
					t.Error("owner request exposed the administrator credential in a header")
				}
			}
		}
		if r.URL.Path != "/guest/owner" {
			t.Error("unexpected owner route")
		}
		w.Header().Set("Server", web.Name)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"ok":true,"data":{"instance":"`+base64.RawURLEncoding.EncodeToString(make([]byte, 32))+`"}}`)
			return
		}
		posts.Add(1)
		if r.Method != http.MethodPost || r.Header.Get(web.GuestOwnerProofHeader) == "" {
			t.Error("owner request has no proof")
		}
		io.WriteString(w, `{"ok":true,"data":[]}`)
	}))
	defer local.Close()
	host, port, err := net.SplitHostPort(local.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	code, out, _, _ := runBeam(t, "web", "--host", host, "--port", port, "--guest-list")
	if code != 0 || out != "No active guest passes.\n" || posts.Load() != 1 {
		t.Fatal("owner list did not complete its challenge and proof")
	}
}
