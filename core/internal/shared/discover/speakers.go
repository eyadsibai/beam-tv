package discover

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/drivers/heos"
	"github.com/eyadsibai/rimokon/core/internal/drivers/sonos"
)

// A service is only a hint. Its sender must answer its own fixed control or
// description endpoint before it is classified as a speaker.
type speakerHints struct{ sonos, heos bool }

func speakerAdvertisements(answers []Answer) map[netip.Addr]speakerHints {
	found := map[netip.Addr]speakerHints{}
	for _, a := range answers {
		for _, s := range a.Services {
			h := found[a.From]
			switch s.Type {
			case SonosService:
				h.sonos = true
			case HEOSService:
				h.heos = true
			default:
				continue
			}
			found[a.From] = h
		}
	}
	return found
}

// speakerGroup is the view of a verified speaker, not a list of addresses to
// contact. Only independently found members may be collapsed into a group.
type speakerGroup struct {
	id      string
	leader  netip.Addr
	members map[netip.Addr]string
	bonded  map[netip.Addr]bool
}

const speakerDescriptionTimeout = 2 * time.Second

// speakerDescription supplements an unknown or generic renderer and existing
// speakers. A recognised TV's kind is never overridden by an open speaker
// port or an unauthenticated advertisement.
func speakerDescription(ctx context.Context, ip netip.Addr, kind string, d description, ports map[int]bool, h speakerHints) (string, description, speakerGroup) {
	if ctx.Err() != nil || !Allowed(ip.String()) {
		return kind, d, speakerGroup{}
	}
	ctx, cancel := context.WithTimeout(ctx, speakerDescriptionTimeout)
	defer cancel()
	generic := kind == "" || kind == "dlna"
	if (generic || kind == "sonos") && (ports[sonosPort] || h.sonos) {
		if desc, group, ok := sonosDescription(ctx, ip); ok {
			return "sonos", desc, group
		}
	}
	if (generic || kind == "heos") && (ports[heosPort] || h.heos) {
		if desc, group, ok := heosDescription(ctx, ip); ok {
			return "heos", desc, group
		}
	}
	if (generic || kind == "musiccast") && ports[musicCastPort] {
		if desc, ok := musicCastDescription(ctx, ip); ok {
			return "musiccast", desc, speakerGroup{}
		}
	}
	return kind, d, speakerGroup{}
}

func sonosDescription(ctx context.Context, ip netip.Addr) (description, speakerGroup, bool) {
	body := ask(ctx, "http://"+ip.String()+":1400/xml/device_description.xml", ip)
	var doc struct {
		XMLName xml.Name `xml:"root"`
		Device  struct {
			Type string `xml:"deviceType"`
			UID  string `xml:"UDN"`
		} `xml:"device"`
	}
	if xml.Unmarshal(body, &doc) != nil || strings.TrimSpace(doc.Device.Type) != "urn:schemas-upnp-org:device:ZonePlayer:1" {
		return description{}, speakerGroup{}, false
	}
	d := describe(body)
	uid, valid := strings.CutPrefix(strings.TrimSpace(doc.Device.UID), "uuid:RINCON_")
	id := "RINCON_" + uid
	if !valid || uid == "" || len(id) > 128 || !strings.Contains(strings.ToLower(d.maker), "sonos") || d.name == "" || d.model == "" {
		return description{}, speakerGroup{}, false
	}
	g := sonos.ReadGroup(ctx, ip, id)
	return d, speakerGroup{id: id, leader: g.Leader, members: g.Members, bonded: g.Bonded}, true
}

func heosDescription(ctx context.Context, ip netip.Addr) (description, speakerGroup, bool) {
	players := heos.ReadPlayers(ctx, ip)
	var self *heos.DiscoveryPlayer
	for _, player := range players {
		if player.IP == ip {
			if self != nil {
				return description{}, speakerGroup{}, false
			}
			self = &player
		}
	}
	if self == nil {
		return description{}, speakerGroup{}, false
	}
	name, model := short(Clean(self.Name)), short(Clean(self.Model))
	if name == "" || model == "" {
		return description{}, speakerGroup{}, false
	}
	d := description{name: name, model: model, maker: "HEOS", heos: true}
	group := speakerGroup{id: self.PID}
	if self.Group == "" {
		return d, group, true
	}
	group.members = map[netip.Addr]string{}
	for _, player := range players {
		if player.Group != self.Group && player.PID != self.Group {
			continue
		}
		if before := group.members[player.IP]; before != "" && before != player.PID {
			return d, speakerGroup{id: self.PID}, true
		}
		group.members[player.IP] = player.PID
		if len(group.members) > 128 {
			return d, speakerGroup{id: self.PID}, true
		}
		if player.PID == self.Group {
			if group.leader.IsValid() && group.leader != player.IP {
				return d, speakerGroup{id: self.PID}, true
			}
			group.leader = player.IP
		}
	}
	return d, group, true
}

// MusicCast uses the documented YXC device and network descriptions over its
// HTTP endpoint. Generic web servers, error replies and missing identity
// fields are insufficient evidence of a speaker.
func musicCastDescription(ctx context.Context, ip netip.Addr) (description, bool) {
	base := "http://" + ip.String() + "/YamahaExtendedControl/v1/system/"
	var info struct {
		Code     *int    `json:"response_code"`
		Model    string  `json:"model_name"`
		ID       string  `json:"device_id"`
		SystemID string  `json:"system_id"`
		Version  float64 `json:"api_version"`
	}
	if json.Unmarshal(ask(ctx, base+"getDeviceInfo", ip), &info) != nil || info.Code == nil || *info.Code != 0 || info.Version <= 0 {
		return description{}, false
	}
	// YXC introduced device_id in API 1.17. Earlier versions returned
	// system_id. Only a device_id is used to know the speaker again (the driver's ID).
	if strings.TrimSpace(info.ID) == "" && (info.Version >= 1.17 || strings.TrimSpace(info.SystemID) == "") {
		return description{}, false
	}
	var network struct {
		Code *int   `json:"response_code"`
		Name string `json:"network_name"`
	}
	model := short(Clean(info.Model))
	if model == "" || json.Unmarshal(ask(ctx, base+"getNetworkStatus", ip), &network) != nil || network.Code == nil || *network.Code != 0 {
		return description{}, false
	}
	name := short(Clean(network.Name))
	if name == "" {
		return description{}, false
	}
	return description{name: name, maker: "Yamaha", model: model, musicCast: true}, true
}

// Collapse only speakers with mutually corroborated topology and a locally
// confirmed coordinator. Keep who the members are, for settings lookup and to name them.
func collapseSpeakerGroups(devices []Device, groups []speakerGroup) []Device {
	byIP := map[netip.Addr]int{}
	for i, d := range devices {
		if groups[i].id != "" {
			ip, _ := netip.ParseAddr(d.IP)
			byIP[ip] = i
		}
	}
	for i, group := range groups {
		ip, _ := netip.ParseAddr(devices[i].IP)
		j, ok := byIP[group.leader]
		if !ok || j == i || devices[i].Kind != devices[j].Kind || groups[j].leader != group.leader {
			continue
		}
		if group.members[group.leader] != groups[j].id || groups[j].members[ip] != group.id {
			continue
		}
		devices[j].Members = append(devices[j].Members, Member{IP: devices[i].IP, Name: devices[i].Name, Bonded: groups[j].bonded[ip]})
		devices[i].Kind = ""
	}
	return slices.DeleteFunc(devices, func(d Device) bool { return d.Kind == "" })
}
