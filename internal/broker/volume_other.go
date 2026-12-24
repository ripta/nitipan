//go:build !darwin && !linux

package broker

import "fmt"

// SystemVolume cannot check a volume off macOS and Linux.
type SystemVolume struct{}

// Local always fails, since no check is written for this platform.
func (SystemVolume) Local(dir string) error {
	return fmt.Errorf("cannot check whether %s is on a local volume on this platform: %w", dir, ErrStoreVolume)
}
