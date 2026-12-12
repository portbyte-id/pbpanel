package isolation

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// The uid and gid range site users are allocated from (decision D1). The range is
// reserved for the panel: a number is never handed out while another account or
// group uses it, and the site_users table keeps it while the row lives.
const (
	IDMin = 20000
	IDMax = 29999
)

// maxName is the longest user name the host accepts comfortably (useradd's limit
// is 32; the prefix takes two characters).
const maxName = 32

// ErrNoFreeID means every number in the range is in use.
var ErrNoFreeID = errors.New("isolation: no free uid or gid left in the site range")

// ErrHardLink is a file with more than one name that the walk may not take over.
var ErrHardLink = errors.New("isolation: file has a hard link")

// UserName is the system user of a PHP pool: `s_` and the pool name, cut to the
// host's limit. Pool names are already [a-z0-9_]{1,48} and unique.
func UserName(pool string) string {
	name := "s_" + pool
	if len(name) > maxName {
		name = name[:maxName]
	}
	return name
}

// Accounts is the part of the OS the isolation jobs use. osdep.Ubuntu implements it.
type Accounts interface {
	// EnsureSystemUser makes the account and its same-numbered group exist with
	// exactly these numbers and refuses an account that exists with others.
	EnsureSystemUser(ctx context.Context, name string, uid, gid int) error
	// AddToGroup and RemoveFromGroup change supplementary membership; both are idempotent.
	AddToGroup(ctx context.Context, user, group string) error
	RemoveFromGroup(ctx context.Context, user, group string) error
	// IsMember reports whether user is a supplementary member of group.
	IsMember(ctx context.Context, user, group string) (bool, error)
	// RemoveSiteUser deletes a site account and its group. It refuses a name without the site prefix.
	RemoveSiteUser(ctx context.Context, name string) error
	// IDFree reports whether no account and no group uses the number.
	IDFree(ctx context.Context, id int) (bool, error)
}

// Allocate returns the smallest number in the range that is neither in used nor
// taken on the host. used is the set the store holds.
func Allocate(ctx context.Context, acc Accounts, used map[int]bool) (int, error) {
	for id := IDMin; id <= IDMax; id++ {
		if used[id] {
			continue
		}
		free, err := acc.IDFree(ctx, id)
		if err != nil {
			return 0, err
		}
		if free {
			return id, nil
		}
	}
	return 0, ErrNoFreeID
}

// ValidUserName checks a site user name before it is written into a pool file or a
// unit: the prefix, the length and the characters a useradd name may carry.
func ValidUserName(name string) error {
	if !strings.HasPrefix(name, "s_") || len(name) > maxName || len(name) < 3 {
		return fmt.Errorf("isolation: %q is not a site user name", name)
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return fmt.Errorf("isolation: %q has a character a user name cannot carry", name)
		}
	}
	return nil
}

// File-type bits of st_mode, as the journal stores them.
const (
	sIFMT  = 0o170000
	sIFLNK = 0o120000
)
