package boot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// SystemdUnitDown checks whether a handed-off systemd unit has already failed
// or gone inactive. It returns ("", false) while the unit is starting/active
// or when systemctl cannot be queried.
func SystemdUnitDown(ctx context.Context, unit string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"show", "-p", "ActiveState", "-p", "Result", unit}
	if os.Geteuid() != 0 {
		args = append([]string{"--user"}, args...)
	}
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err != nil {
		return "", false
	}
	return parseSystemdUnitState(unit, string(out))
}

func parseSystemdUnitState(unit, out string) (string, bool) {
	var active, result string
	for line := range strings.SplitSeq(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "ActiveState":
			active = v
		case "Result":
			result = v
		}
	}
	switch active {
	case "failed":
		if result != "" && result != "success" {
			return fmt.Sprintf("systemd unit %s failed (%s)", unit, result), true
		}
		return fmt.Sprintf("systemd unit %s failed", unit), true
	case "inactive":
		return fmt.Sprintf("systemd unit %s is inactive", unit), true
	default:
		return "", false
	}
}
