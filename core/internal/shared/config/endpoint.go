package config

import "strconv"

// DefaultAPIPort reports whether a profile specifies the API port probed by
// discovery. A configured custom port can belong to a different receiver.
func DefaultAPIPort(tv *Dict, standard int) bool {
	if raw := tv.Value("api_port"); raw != "" {
		port, err := strconv.Atoi(raw)
		return err == nil && port == standard
	}
	return true
}

// SaveEndpointMAC remembers the identity of the one named endpoint. A change
// of its address or port while status was running invalidates the observation.
// Other entries at the same host may use a different API port.
func SaveEndpointMAC(kind, name, host, apiPort, mac string) error {
	return changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		_, all := TVs(s)
		tv := all[name]
		if tv == nil || tv.Value("kind") != kind || tv.Value("host") != host || tv.Value("api_port") != apiPort || tv.Value("mac") != "" || mac == "" {
			return nil
		}
		updated := tv.Copy()
		updated.Set("mac", mac)
		return c.saveTV(name, updated)
	})
}
