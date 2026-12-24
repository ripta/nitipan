package broker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// localTypeNames are the type names, as the mount table gives them, that the broker may keep a store on.
var localTypeNames = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true}

// mountEscapes undoes the octal escapes of a path in the mount table.
var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// wantTempVolume is the verdict SystemVolume owes a temp directory, from the type name of its mount. That
// is a source apart from the statfs number the broker reads. A container's temp directory is often an
// overlay, which is refused.
func wantTempVolume(t *testing.T, dir string) error {
	t.Helper()

	if localTypeNames[mountType(t, dir)] {
		return nil
	}

	return ErrStoreVolume
}

// mountType is the filesystem type of the deepest mount that holds dir. A later mount at the same point
// hides an earlier one.
func mountType(t *testing.T, dir string) string {
	t.Helper()

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	table, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}

	var deepest, fsType string

	for line := range strings.Lines(string(table)) {
		mount, tail, found := strings.Cut(line, " - ")
		fields, super := strings.Fields(mount), strings.Fields(tail)

		if !found || len(fields) < 5 || len(super) == 0 {
			continue
		}

		point := mountEscapes.Replace(fields[4])
		holds := resolved == point || strings.HasPrefix(resolved, strings.TrimSuffix(point, "/")+"/")

		if holds && len(point) >= len(deepest) {
			deepest, fsType = point, super[0]
		}
	}

	if fsType == "" {
		t.Fatalf("no mount holds %s", resolved)
	}

	return fsType
}
