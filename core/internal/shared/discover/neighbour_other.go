//go:build !linux

package discover

func nativeMAC(host string) (string, bool) { return "", false }
