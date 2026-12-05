//go:build !linux

package hub

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// psField runs ps for one pid and field, wide enough that a long command line is not truncated. It
// returns an error whenever ps said nothing usable: callers must treat that as "unknown", never as
// "the process is not ours".
var psField = readField // a test makes the process table unreadable

func readField(pid int, field string) (string, error) {
	if pid <= 0 {
		return "", errProcessGone
	}
	cmd := exec.Command("ps", "-p", strconv.Itoa(pid), "-ww", "-o", field+"=")
	cmd.Env = append(os.Environ(), "COLUMNS=4096")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("ps -p %d -o %s: %w", pid, field, err)
	}
	return strings.TrimSpace(string(out)), nil
}
