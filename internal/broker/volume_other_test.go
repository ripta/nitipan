//go:build !darwin && !linux

package broker

import "testing"

// wantTempVolume is the verdict SystemVolume owes a temp directory on a platform with no check.
func wantTempVolume(*testing.T, string) error { return ErrStoreVolume }
