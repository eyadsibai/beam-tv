package mpris

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// leaverEnv makes this test program a child that leaves its parent's session (setsid), says
// its pid in the file named, and sleeps: TestCommand_AChildThatLeftTheGroup's, with no need for
// util-linux's setsid, which a Nix build's sandbox hasn't.
const leaverEnv = "BEAM_MPRIS_TEST_LEAVER"

// Nothing here reads or writes your settings or your log: HOME and XDG's folders are a
// scratch folder's.
func TestMain(m *testing.M) {
	if pidFile := os.Getenv(leaverEnv); pidFile != "" {
		_, _ = syscall.Setsid()                                             // if it can't, the kill reaches it, and the test's Kill says so
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600) // if it can't, the test says the child never said its pid
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "beam-mpris-test-")
	if err != nil {
		panic(err)
	}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "XDG_CACHE_HOME"} {
		os.Setenv(k, dir)
	}
	os.Unsetenv("DBUS_SESSION_BUS_ADDRESS")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
