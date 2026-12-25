package doctor

import "testing"

func TestRokuNeedsNoCastingFirewallRule(t *testing.T) {
	l := newLab(t, "tv.roku.kind='roku'\ntv.roku.host='127.0.0.1'\n")
	l.tools["ufw"] = true
	// The rules are intentionally missing. There is no inbound media traffic
	// to permit for a Roku, so it shouldn't advise reading them with sudo.
	if got := l.check("casting", "firewall"); got != (Check{}) {
		t.Fatalf("Roku-only firewall guidance: %+v", got)
	}
	l.write(l.root+"/etc/ufw/user.rules", "")
	if got := l.check("casting", "firewall lets roku in"); got != (Check{}) {
		t.Fatalf("Roku-only rule: %+v", got)
	}
}
