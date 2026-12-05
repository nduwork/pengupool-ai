package hub

import (
	"os"
	"strings"
	"testing"
	"time"
)

// On Linux the hub reads a pid's command line and start time from /proc, in ps's formats.
func TestProcFieldsOnLinux(t *testing.T) {
	line, err := procCommandLine(os.Getpid())
	if err != nil || !strings.Contains(line, os.Args[0]) {
		t.Fatalf("command line %q, %v", line, err)
	}
	started, err := procStartTime(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(started); d < 0 || d > 30*time.Minute {
		t.Fatalf("this test started %s ago?", d)
	}
	if _, err := procCommandLine(1 << 30); err == nil {
		t.Fatal("a pid that doesn't exist has a command line")
	}
}
