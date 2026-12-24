package screen

import (
	"fmt"
	"strconv"
	"strings"
)

// Ports are ports of Sunshine that Moonlight on the TV connects to, of one protocol.
type Ports struct {
	Proto string // tcp or udp
	Nums  []int
	Rule  string // as a rule of ufw names them
}

func (p Ports) String() string {
	if p.Proto == "udp" {
		return fmt.Sprintf("UDP %d to %d", p.Nums[0], p.Nums[len(p.Nums)-1])
	}
	var nums []string
	for _, n := range p.Nums {
		nums = append(nums, strconv.Itoa(n))
	}
	return "TCP " + strings.Join(nums, ", ")
}

// ListPorts names them all.
func ListPorts(ports []Ports) string {
	var all []string
	for _, p := range ports {
		all = append(all, p.String())
	}
	return strings.Join(all, " and ")
}

// SunshinePorts are those the TV needs, by the settings in ~/.config (confDir) that Sunshine
// last started with. used is false when the wireless screen has never been on here. Sunshine's
// own page (47990), where a PIN is typed, is none of them: the TV has no business there.
func SunshinePorts(confDir string) (ports []Ports, used bool) {
	s := &Screen{ConfDir: confDir}
	base := s.port()
	if base < 1029 || base > 65514 { // Sunshine doesn't take it
		base = 47989
	}
	return []Ports{
		{"tcp", []int{base - 5, base, base + 21}, fmt.Sprintf("%d,%d,%d", base-5, base, base+21)},
		{"udp", []int{base + 9, base + 10, base + 11}, fmt.Sprintf("%d:%d", base+9, base+11)},
	}, exists(s.confFile())
}
