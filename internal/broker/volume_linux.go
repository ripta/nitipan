package broker

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Each index is out of range, and the build fails, when a number here differs from the kernel's.
var (
	_ = [1]struct{}{}[magicExt^unix.EXT4_SUPER_MAGIC]
	_ = [1]struct{}{}[magicXFS^unix.XFS_SUPER_MAGIC]
	_ = [1]struct{}{}[magicBtrfs^unix.BTRFS_SUPER_MAGIC]
	_ = [1]struct{}{}[magicNFS^unix.NFS_SUPER_MAGIC]
	_ = [1]struct{}{}[magicCeph^unix.CEPH_SUPER_MAGIC]
	_ = [1]struct{}{}[magicOverlay^unix.OVERLAYFS_SUPER_MAGIC]
	_ = [1]struct{}{}[magicTmpfs^unix.TMPFS_MAGIC]
)

// SystemVolume asks statfs what filesystem a directory is on.
type SystemVolume struct{}

// Local refuses a filesystem that is not known to keep the store on a local disk.
func (SystemVolume) Local(dir string) error {
	var st unix.Statfs_t

	if err := unix.Statfs(dir, &st); err != nil {
		return fmt.Errorf("checking the volume of %s: %w", dir, err)
	}

	// The type's width and sign differ by architecture. Every magic number fits in 32 bits.
	return linuxVolume(dir, uint32(st.Type))
}
