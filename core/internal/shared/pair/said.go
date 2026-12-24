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
// has its word kept for no key.

const refused, taken = "refused ", "taken "

func saidFile(keyFile string) string { return keyFile + ".said" }

// about names a key at an address, without saying either.
func about(key, host string) string {
	sum := sha256.Sum256([]byte(host + "\x00" + key))
	return hex.EncodeToString(sum[:])
}

func said(keyFile string) string {
	word, _ := os.ReadFile(saidFile(keyFile))
	return string(word)
}

// Refused notes that the TV at host asked whether to pair when it was shown key, or said no. A note that
// can't be written changes nothing: the TV asks again.
func Refused(keyFile, key, host string) {
	if word := refused + about(key, host); said(keyFile) != word {
		config.WritePrivate(saidFile(keyFile), []byte(word))
	}
}

// Taken notes that the TV at host let this computer in, with key or, "", without one.
func Taken(keyFile, key, host string) {
	if key != "" {
		os.Remove(saidFile(keyFile))
	} else if word := taken + about(key, host); said(keyFile) != word {
		config.WritePrivate(saidFile(keyFile), []byte(word))
	}
}

// NotPaired says that the TV at host would ask if it was shown key, as far as is known here.
func NotPaired(keyFile, key, host string) bool {
	if key == "" {
		return said(keyFile) != taken+about(key, host)
	}
	return said(keyFile) == refused+about(key, host)
}
