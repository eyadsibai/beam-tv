package pair

import (
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// What a TV last said to a saved key is kept beside the key, so that nothing shows the key again by
// itself once the TV has refused it (#884): showing it has the TV ask. It's kept for that key at that
// address only. A TV that lets this computer in without giving it a key (some older Samsungs)
// has that kept for the TV itself, at that address.

const refused, letIn = "refused ", "let in "

func saidFile(keyFile string) string { return keyFile + ".said" }

// about names a key, or a TV, at an address, without saying either.
func about(what, host string) string {
	sum := sha256.Sum256([]byte(host + "\x00" + what))
	return hex.EncodeToString(sum[:])
}

func said(keyFile string) string {
	word, _ := os.ReadFile(saidFile(keyFile))
	return string(word)
}

// say notes word. A note that can't be written changes nothing: the TV asks again.
func say(keyFile, word string) {
	if said(keyFile) != word {
		config.WritePrivate(saidFile(keyFile), []byte(word))
	}
}

// Refused notes that the TV at host asked whether to pair when it was shown key ("": none), or said no.
func Refused(keyFile, key, host string) { say(keyFile, refused+about(key, host)) }

// Taken notes that the TV took the key in keyFile.
func Taken(keyFile string) { os.Remove(saidFile(keyFile)) }

// LetIn notes that tv, at host, let this computer in without a key.
func LetIn(keyFile, tv, host string) { say(keyFile, letIn+about(tv, host)) }

// NotPaired says that the TV at host would ask if it was shown key, as far as is known here.
func NotPaired(keyFile, key, host string) bool {
	return key == "" || said(keyFile) == refused+about(key, host)
}

// WithoutKey says whether tv, at host, lets this computer in without a key, and whether anything was noted.
func WithoutKey(keyFile, tv, host string) (in, noted bool) {
	word := said(keyFile)
	return word == letIn+about(tv, host), word != ""
}
