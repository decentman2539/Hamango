package scan

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestReliableNotifications(t *testing.T) {
	for _, fs := range []uint32{unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.TMPFS_MAGIC, unix.OVERLAYFS_SUPER_MAGIC} {
		if !reliableNotificationFS(fs) {
			t.Errorf("local filesystem %#x unnecessarily downgraded", fs)
		}
	}
	for _, fs := range []uint32{
		unix.NFS_SUPER_MAGIC, unix.CIFS_SUPER_MAGIC, unix.SMB_SUPER_MAGIC, unix.SMB2_SUPER_MAGIC,
		unix.V9FS_MAGIC, unix.CEPH_SUPER_MAGIC, unix.FUSE_SUPER_MAGIC, unix.AFS_SUPER_MAGIC,
		unix.AFS_FS_MAGIC, unix.CODA_SUPER_MAGIC, unix.NCP_SUPER_MAGIC, unix.OCFS2_SUPER_MAGIC,
	} {
		if reliableNotificationFS(fs) {
			t.Errorf("trusted remote changes on filesystem %#x", fs)
		}
	}
	if ReliableNotifications(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("trusted a filesystem that could not be inspected")
	}
}
