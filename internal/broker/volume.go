package broker

import "fmt"

// The filesystem magic numbers that statfs reports on Linux. They are declared here, and not taken from
// golang.org/x/sys, so that the verdict on them builds and is tested on every platform.
const (
	// ext2, ext3, and ext4 share one number, so statfs cannot tell them apart.
	magicExt     uint32 = 0xef53
	magicXFS     uint32 = 0x58465342
	magicBtrfs   uint32 = 0x9123683e
	magicNFS     uint32 = 0x6969
	magicCeph    uint32 = 0x00c36400
	magicOverlay uint32 = 0x794c7630
	magicTmpfs   uint32 = 0x01021994
)

type filesystem struct {
	name string

	// allowed marks a local filesystem whose fsync reaches a disk that outlives the process.
	allowed bool
}

var linuxFilesystems = map[uint32]filesystem{
	magicExt:     {name: "ext2/ext3/ext4", allowed: true},
	magicXFS:     {name: "XFS", allowed: true},
	magicBtrfs:   {name: "Btrfs", allowed: true},
	magicNFS:     {name: "NFS"},
	magicCeph:    {name: "CephFS"},
	magicOverlay: {name: "overlay"},
	magicTmpfs:   {name: "tmpfs"},
}

// linuxVolume judges the filesystem type of dir on Linux. It refuses every type it does not know.
func linuxVolume(dir string, magic uint32) error {
	fs, known := linuxFilesystems[magic]
	if fs.allowed {
		return nil
	}

	if !known {
		fs.name = fmt.Sprintf("an unknown filesystem (type 0x%x)", magic)
	}

	return fmt.Errorf("%s is on %s, and the store needs ext4, XFS, or Btrfs: %w", dir, fs.name, ErrStoreVolume)
}
