package urlopen

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A server that takes the connection and doesn't answer in time is Python's bare
// TimeoutError (listen again), not a URLError.
func TestOpenHeaderTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			time.Sleep(2 * time.Second)
			c.Close()
		}
	}()
	_, err = Open("http://"+ln.Addr().String()+"/", nil, nil, 200*time.Millisecond)
	if ue, ok := err.(URLError); !ok || !ue.HeaderTimeout {
		t.Errorf("err = %#v", err)
	}
}

func TestScrub(t *testing.T) {
	u := "https://x.test/a?sessionToken=abc%2Fd"
	for in, want := range map[string]string{
		`Get "` + u + `": EOF`:           `Get "the link": EOF`,
		"bad query sessionToken=abc%2Fd": "bad query ...",
		"nothing to take out":            "nothing to take out",
	} {
		if got := Scrub(in, u); got != want {
			t.Errorf("Scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

// An answer that isn't 2xx is urllib's HTTPError; one that is comes back as it is.
func TestTextAndHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone" {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("%s %q", r.Method, r.Header.Get("Content-Type"))
		}
		r.ParseForm()
		w.Write([]byte("got " + r.PostForm.Get("a") + " \xff"))
	}))
	defer srv.Close()
	text, err := Text(srv.URL+"/", []byte(Form{"a", "x y"}.Encode()), nil, 5*time.Second)
	if err != nil || text != "got x y " {
		t.Errorf("%q %v", text, err)
	}
	_, err = Text(srv.URL+"/gone?token=secret", nil, nil, 5*time.Second)
	if err == nil || err.Error() != "HTTP Error 404: Not Found" {
		t.Errorf("%v", err)
	}
	// Refused: urllib's words, and never the link
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	_, err = Text("http://"+addr+"/x?token=secret", nil, nil, 5*time.Second)
	if err == nil || !strings.HasPrefix(err.Error(), "<urlopen error ") || strings.Contains(err.Error(), "secret") {
		t.Errorf("%v", err)
	}
}

func TestForm(t *testing.T) {
	f := Form{"a", "1", "b c", "x&y", "d", ""}
	if got, want := f.Encode(), "a=1&b+c=x%26y&d="; got != want {
		t.Errorf("Encode() = %q, want %q", got, want)
	}
	g := f.With("b c", "2", "e", "3")
	if got, want := g.Encode(), "a=1&b+c=2&d=&e=3"; got != want {
		t.Errorf("With(...) = %q, want %q", got, want)
	}
	if f[3] != "x&y" {
		t.Error("With changed the form it was called on")
	}
}
