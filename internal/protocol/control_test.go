package protocol

import (
	"slices"
	"testing"
)

// A host on macOS adds host.macos to hello.ok's capabilities; any other host advertises the list as is.
func TestHostCapabilitiesNameMacOS(t *testing.T) {
	if got := HostCapabilities("darwin"); len(got) != len(Capabilities)+1 || got[len(got)-1] != CapHostMacOS {
		t.Fatalf("darwin: %v", got)
	}
	if got := HostCapabilities("linux"); slices.Contains(got, CapHostMacOS) || len(got) != len(Capabilities) {
		t.Fatalf("linux: %v", got)
	}
	if slices.Contains(Capabilities, CapHostMacOS) {
		t.Fatal("HostCapabilities(darwin) wrote into Capabilities")
	}
}
