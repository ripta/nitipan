package broker

import "testing"

// wantTempVolume is the verdict SystemVolume owes a temp directory, which macOS keeps on a local disk.
func wantTempVolume(*testing.T, string) error { return nil }
