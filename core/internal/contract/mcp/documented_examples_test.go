//go:build linux || darwin

package mcp

import "testing"

func TestDocsExactBedroomMCP(t *testing.T) {
	f := newFixture(t)
	c := f.client("-t", "bedroom")
	result := c.result("initialize", object{"protocolVersion": "2025-06-18", "capabilities": object{}, "clientInfo": object{"name": "docs audit", "version": "1"}})
	same(t, result["protocolVersion"], "2025-06-18")
	c.notify("notifications/initialized", nil)
	c.ok("volume", object{"action": "up"})
	f.last("-t", "bedroom", "vol", "up")
	c.ok("volume", object{"action": "up", "tv": "living_room"})
	f.last("-t", "living_room", "vol", "up")
}
