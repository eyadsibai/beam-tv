//go:build linux || darwin

package sonos

// A grouped fixture has distinct rooms and shared topology. Each room keeps its
// own playback state, so a command accidentally sent to a member is observable.
type groupMember struct {
	host, uid, name string
	port            int
}

// Group forms one simulated group, with coordinator first. Start all the rooms
// before forming the group. Each advertises identical topology.
func Group(coordinator *Sim, members ...*Sim) {
	rooms := append([]*Sim{coordinator}, members...)
	group := make([]groupMember, 0, len(rooms))
	for _, room := range rooms {
		room.mu.Lock()
		group = append(group, groupMember{room.host, room.uid, room.name, room.port})
		room.mu.Unlock()
	}
	for _, room := range rooms {
		room.mu.Lock()
		room.group = group
		room.mu.Unlock()
	}
}

// Track supplies a fixture's position and media metadata as Sonos returns it.
// Metadata and MediaMetadata are decoded DIDL-Lite XML (or an empty string).
type Track struct {
	Number, Duration, URI, Position, Metadata string
	MediaURI, MediaMetadata, EventMetadata    string
}

// SetTrack changes the track and source without changing playback state.
func (s *Sim) SetTrack(track Track) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.track = &track
}
