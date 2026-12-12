//go:build !linux

package isolation

// OSOwners is unavailable off Linux.
type OSOwners struct{ Root string }

// Lchown implements Owners.
func (OSOwners) Lchown(string, int, int) error { return ErrNotLinux }

// Chmod implements Owners.
func (OSOwners) Chmod(string, uint32) error { return ErrNotLinux }
