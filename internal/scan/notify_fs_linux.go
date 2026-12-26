package scan

import "golang.org/x/sys/unix"

// ReliableNotifications reports whether scheduled scans may rely on local
// change events. An unavailable mount cannot establish a reliable baseline.
func ReliableNotifications(root string) bool {
	var fs unix.Statfs_t
	return unix.Statfs(root, &fs) == nil && reliableNotificationFS(uint32(fs.Type))
}

func reliableNotificationFS(magic uint32) bool {
	// Another client can change these files without notifying local inotify
	// watchers. FUSE also covers remote mounts such as SSHFS.
	switch magic {
	case unix.NFS_SUPER_MAGIC, unix.CIFS_SUPER_MAGIC, unix.SMB_SUPER_MAGIC, unix.SMB2_SUPER_MAGIC,
		unix.V9FS_MAGIC, unix.CEPH_SUPER_MAGIC, unix.FUSE_SUPER_MAGIC, unix.AFS_SUPER_MAGIC,
		unix.AFS_FS_MAGIC, unix.CODA_SUPER_MAGIC, unix.NCP_SUPER_MAGIC, unix.OCFS2_SUPER_MAGIC:
		return false
	}
	return true
}
