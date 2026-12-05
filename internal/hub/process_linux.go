package hub

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// psField reads a pid's command line or start time from /proc, the two fields the hub asks ps for
// elsewhere: busybox ps has no -ww and a slim image may have no ps at all. The start time is
// printed as ps's lstart would print it, so the callers parse one format. Like ps, it returns an
// error whenever /proc said nothing usable: callers treat that as "unknown".
var psField = readField // a test makes the process table unreadable

func readField(pid int, field string) (string, error) {
	if pid <= 0 {
		return "", errProcessGone
	}
	dir := "/proc/" + strconv.Itoa(pid)
	switch field {
	case "command":
		b, err := os.ReadFile(dir + "/cmdline")
		if err != nil {
			return "", fmt.Errorf("read %s/cmdline: %w", dir, err)
		}
		return strings.TrimSpace(string(bytes.ReplaceAll(bytes.TrimRight(b, "\x00"), []byte{0}, []byte{' '}))), nil
	case "lstart":
		started, err := procStarted(dir)
		if err != nil {
			return "", err
		}
		return started.Local().Format("Mon Jan _2 15:04:05 2006"), nil
	}
	return "", fmt.Errorf("psField: no /proc reading for %q", field)
}

// clockTicks is the kernel's USER_HZ, the unit of /proc/<pid>/stat's start time: 100 on every Linux
// architecture Go builds for. ponytail: fixed, read sysconf(_SC_CLK_TCK) if a kernel ever differs.
const clockTicks = 100

// procStarted is when the process started: its start time in ticks after boot (field 22 of
// /proc/<pid>/stat) plus the boot time (btime in /proc/stat).
func procStarted(dir string) (time.Time, error) {
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return time.Time{}, fmt.Errorf("read %s/stat: %w", dir, err)
	}
	// The command name (field 2) is in parentheses and may hold spaces: count fields after the last ")".
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return time.Time{}, fmt.Errorf("%s/stat: no command name", dir)
	}
	f := strings.Fields(string(stat[i+1:])) // f[0] is field 3
	if len(f) < 20 {
		return time.Time{}, fmt.Errorf("%s/stat: %d fields", dir, len(f)+2)
	}
	ticks, err := strconv.ParseInt(f[19], 10, 64) // field 22
	if err != nil {
		return time.Time{}, fmt.Errorf("%s/stat start time: %w", dir, err)
	}
	all, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for _, line := range strings.Split(string(all), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			boot, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, err
			}
			return time.Unix(boot+ticks/clockTicks, (ticks%clockTicks)*int64(time.Second/clockTicks)), nil
		}
	}
	return time.Time{}, fmt.Errorf("/proc/stat: no btime")
}
