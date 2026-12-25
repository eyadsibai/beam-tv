// Package rokuecp holds the device-info schema shared by the controller and
// discovery. A Roku TV can have an OEM vendor name, and older streaming
// players omit the is-tv element.
package rokuecp

import (
	"encoding/xml"
	"net"
	"strings"
)

type Info struct {
	XMLName       xml.Name `xml:"device-info"`
	Vendor        string   `xml:"vendor-name"`
	Name          string   `xml:"user-device-name"`
	Friendly      string   `xml:"friendly-device-name"`
	FriendlyModel string   `xml:"friendly-model-name"`
	Model         string   `xml:"model-name"`
	TV            string   `xml:"is-tv"`
	Power         string   `xml:"power-mode"`
	Network       string   `xml:"network-type"`
	WiFi          string   `xml:"wifi-mac"`
	Ethernet      string   `xml:"ethernet-mac"`
}

// Valid requires a Roku marker in the manufacturer/model fields and the ECP
// device-info shape. The OEM TV is not identified by user-assigned text.
func (r Info) Valid() bool {
	roku := strings.EqualFold(strings.TrimSpace(r.Vendor), "Roku") || strings.Contains(strings.ToLower(r.FriendlyModel), "roku") || strings.Contains(strings.ToLower(r.Model), "roku")
	tv := strings.TrimSpace(r.TV)
	return roku && strings.TrimSpace(r.Model) != "" && strings.TrimSpace(r.Power) != "" && (tv == "" || tv == "true" || tv == "false")
}

// A missing is-tv was normal on early players. Only an affirmative TV flag
// allows TV-specific power and inputs.
func (r Info) IsTV() bool { return strings.TrimSpace(r.TV) == "true" }
func (r Info) On() bool   { return strings.TrimSpace(r.Power) == "PowerOn" }

func ValidMAC(raw string) string {
	mac, err := net.ParseMAC(strings.TrimSpace(raw))
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return ""
	}
	return mac.String()
}

func (r Info) MAC() string {
	first, second := r.WiFi, r.Ethernet
	if strings.EqualFold(strings.TrimSpace(r.Network), "ethernet") {
		first, second = second, first
	}
	if mac := ValidMAC(first); mac != "" {
		return mac
	}
	return ValidMAC(second)
}
func (r Info) MatchesMAC(mac string) bool {
	return mac != "" && (mac == ValidMAC(r.WiFi) || mac == ValidMAC(r.Ethernet))
}
