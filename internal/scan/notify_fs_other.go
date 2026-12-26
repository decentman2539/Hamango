//go:build !linux

package scan

// ReliableNotifications conservatively requests reconciliation where we
// cannot check the mount's notification semantics.
func ReliableNotifications(string) bool { return false }
