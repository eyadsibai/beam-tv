package route

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

// SSH joins command words before the remote shell sees them. Allow
// neither options nor shell syntax in either owner-supplied field.
var aliasRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var nameRE = regexp.MustCompile(`^[a-z0-9_]+$`)

func wakeArgs(alias, name string) ([]string, error) {
	if !aliasRE.MatchString(alias) || !nameRE.MatchString(name) {
		return nil, errors.New("give wake_relay a single SSH host alias and use a named TV")
	}
	return []string{"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=4", "--", alias, "rimokon", "-t", "=" + name, "on"}, nil
}

// Wake sends no key, packet or device identifier. The relay has its own
// local TV entry, and only the explicit on command opts in.
func Wake(ctx context.Context, alias, name string) error {
	if demomode.Active() != nil {
		return demomode.ErrOutside
	}
	args, err := wakeArgs(alias, name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "ssh", args...).Run(); err != nil {
		return errors.New("the home wake relay failed; check SSH access, the saved host key and the TV name there")
	}
	return nil
}
