package caster

import "github.com/eyadsibai/rimokon/core/internal/shared/route"

// The daemon outlives the command that started it. Read the current
// choice for this exact member. Don't let its predecessor's environment
// select a route for another receiver, or trust a reused name at a new host.
func preference(name, host string) string {
	if host == "" {
		return ""
	}
	if tv := tvLine(name); tv != nil {
		setting := tv.Value("remote")
		if setting == "1" || tv.Value("host") == host {
			return setting
		}
	}
	return ""
}

func remoteReceiver(name, host string) bool {
	return host != "" && route.To(host, preference(name, host)).Remote()
}
