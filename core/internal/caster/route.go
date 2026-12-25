package caster

import "github.com/eyadsibai/rimokon/core/internal/shared/route"

func remoteReceiver(name, host string) bool {
	if name == "" && host == "" {
		return false
	}
	tv := tvLine(name)
	return route.To(host, tv != nil && tv.Value("remote") == "1").Remote()
}
