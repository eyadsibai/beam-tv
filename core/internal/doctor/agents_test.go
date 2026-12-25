package doctor

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorReportsOutdatedAgentSkill(t *testing.T) {
	l := newLab(t, "")
	home := os.Getenv("HOME")
	path := filepath.Join(home, ".claude", "skills", "rimokon")
	old := "old Rimokon skill\n"
	l.write(filepath.Join(path, "SKILL.md"), old)
	l.write(filepath.Join(path, ".rimokon-installed"), fmt.Sprintf("rimokon skill sha256 %x\n", sha256.Sum256([]byte(old))))
	c := l.check("agents", "claude skill")
	if c.Status != Warn || !strings.Contains(c.Detail, "out of date") || c.Fix != "rimokon agents install claude" {
		t.Errorf("doctor missed old skill: %+v", c)
	}
	if got, err := os.ReadFile(filepath.Join(path, "SKILL.md")); err != nil || string(got) != old {
		t.Fatal("doctor changed the skill")
	}
}
