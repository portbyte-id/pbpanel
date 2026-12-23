//go:build linux

package fm

import (
	"context"
	"fmt"

	"github.com/portbyte-id/server-panel/internal/isolation"
)

// OwnerFunc says the owner a real path must have. ok is false for a path the
// hook does not govern, which leaves it as it was created. The sites package
// implements it for paths inside an isolated site's web root (decision D8).
type OwnerFunc func(real string) (uid, gid int, ok bool, err error)

// SetOwner installs the owner hook. Nil, the default, changes no owner.
func (f *FS) SetOwner(o OwnerFunc) { f.owner = o }

// adopt gives a path that was just created, moved, copied or uploaded, and
// everything under it, the owner of the site it now lies in. Folders become
// 0750 and files 0640 there, the modes an isolated site runs with. Without a
// hook, or for a path no site governs, it does nothing.
func (f *FS) adopt(clean string) error {
	if f.owner == nil {
		return nil
	}
	p, err := f.parentOf(clean)
	if err != nil {
		return err
	}
	defer p.close()
	real := p.full()
	uid, gid, ok, err := f.owner(real)
	if err != nil {
		return fmt.Errorf("fm: owner of %s: %w", real, err)
	}
	if !ok {
		return nil
	}
	// Through the open folder the owner was decided for, not its path: the site
	// can swap a folder on that path for a symlink in between.
	name := p.base
	if name == "" {
		name = "."
	}
	if _, err := isolation.ChownTreeAt(context.Background(), p.fd, name, real, uid, gid, 0o750, 0o640, nil, nil); err != nil {
		return fmt.Errorf("fm: give %s to the site owner: %w", real, err)
	}
	return nil
}
