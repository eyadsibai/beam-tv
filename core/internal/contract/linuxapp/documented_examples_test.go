//go:build linux

package linuxapp

import "testing"

// The full positional TV name and the exact-name default in the Linux app
// guide work through the real Beam launcher with a stand-in for Quickshell.
func TestDocumentedLinuxWindowNames(t *testing.T) {
	h := choicesHome(t)
	h.ConfigTOML("default = 'bedroom'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.250.250.250'\n[tv.living_room]\nkind = 'lg'\nhost = '127.250.250.250'\n")
	wantChoicesSaid(t, h, []string{"bedroom", "remote", "--window"}, "-p APP ipc call beam request window=remote toggle=false tv=bedroom kind=lg|bedroom|\n", "the remote is controlling bedroom\n")
	h.Beam("use", "=living").Want(2, "", "beam: no TV called 'living' (known: bedroom, living_room)\n")
	wantChoices(t, h, []string{"remote", "--window"}, "-p APP ipc call beam open remote|bedroom|\n")
	h.Beam("use", "=living_room").Want(0, "commands now go to living_room\n", "")
	wantChoices(t, h, []string{"remote", "--window"}, "-p APP ipc call beam open remote|living_room|\n")
	wantChoicesSaid(t, h, []string{"-t", "=living_room", "remote", "--window"}, "-p APP ipc call beam request window=remote toggle=false tv=living_room kind=lg|living_room|\n", "the remote is controlling living_room\n")
}
