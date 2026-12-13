package remotev2

import (
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type vector struct {
	ClientN string  `json:"client_n"`
	ClientE int     `json:"client_e"`
	ServerN string  `json:"server_n"`
	ServerE int     `json:"server_e"`
	Code    string  `json:"code"`
	Secret  *string `json:"secret"`

	client, server *rsa.PublicKey
}

func vectors(t *testing.T) []vector {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(fixtures, "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vs []vector
	if err := json.Unmarshal(text, &vs); err != nil {
		t.Fatal(err)
	}
	key := func(n string, e int) *rsa.PublicKey {
		N, ok := new(big.Int).SetString(n, 16)
		if !ok {
			t.Fatalf("modulus %q", n)
		}
		return &rsa.PublicKey{N: N, E: e}
	}
	for i := range vs {
		vs[i].client, vs[i].server = key(vs[i].ClientN, vs[i].ClientE), key(vs[i].ServerN, vs[i].ServerE)
	}
	return vs
}

// The secret for each code is the library's, and a code it refuses is refused here.
func TestTheSecretVectors(t *testing.T) {
	vs := vectors(t)
	if len(vs) < 6 {
		t.Fatalf("%d vectors", len(vs))
	}
	refused := 0
	for _, v := range vs {
		got, ok := Secret(v.client, v.server, v.Code)
		switch {
		case v.Secret == nil:
			refused++
			if ok {
				t.Errorf("code %s: the library refuses it, here it's %x", v.Code, got)
			}
		case !ok:
			t.Errorf("code %s: refused, the library's secret is %s", v.Code, *v.Secret)
		case hex.EncodeToString(got) != *v.Secret:
			t.Errorf("code %s: %x, want %s", v.Code, got, *v.Secret)
		}
	}
	if refused == 0 || refused == len(vs) {
		t.Errorf("%d of %d refused: the vectors should have both", refused, len(vs))
	}
}

// A code is checked as the library checks it: 6 characters, hex (bytes.fromhex: either
// case, white space between bytes), the first two the secret's first byte.
func TestWhatCodeIsChecked(t *testing.T) {
	v := vectors(t)[0]
	good := v.Code
	for code, want := range map[string]bool{
		good:                  true,
		strings.ToLower(good): true,
		good[:5]:              false, // short
		good + "0":            false, // long
		good[:5] + "G":        false, // not hex
		"":                    false,
		" " + good[:4] + " ":  false, // fromhex(" ABCD ") is fine, but not code[2:] ("BCD ")
		good[:4] + "\u00e9":   false, // 6 bytes but not 6 characters: not hex anyway
	} {
		if _, ok := Secret(v.client, v.server, code); ok != want {
			t.Errorf("%q: %v, want %v", code, ok, want)
		}
	}

	// "AB CD ": white space between bytes; the nonce is the one byte CD. Find the code the
	// TV would show for a one-byte nonce, and see it taken
	h := func(nonce byte) []byte {
		s := sha256.New()
		for _, k := range []*rsa.PublicKey{v.client, v.server} {
			s.Write(k.N.Bytes())
			s.Write(big.NewInt(int64(k.E)).Bytes())
		}
		s.Write([]byte{nonce})
		return s.Sum(nil)
	}
	want := h(0xCD)
	code := fmt.Sprintf("%02X CD ", want[0])
	if got, ok := Secret(v.client, v.server, code); !ok || !bytes.Equal(got, want) {
		t.Errorf("%q: %x %v, want %x", code, got, ok, want)
	}
	if _, ok := Secret(v.client, v.server, fmt.Sprintf("%02X CD ", want[0]+1)); ok {
		t.Error("a wrong first byte with white space")
	}

	for code, want := range map[string]bool{"0A 1B ": true, " A1B2C": false, "A 1B2C": false, "\t1A2B": true, "1A2": false} {
		if _, ok := fromHex(code); ok != want {
			t.Errorf("fromHex(%q): %v, want %v", code, ok, want)
		}
	}
}
