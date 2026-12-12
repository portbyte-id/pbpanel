package osdep

import (
	"context"
	"fmt"
	"strings"
)

// SiteHome is the home directory of a site's user. It does not exist on purpose:
// a site user has no home for a script to write into, and no shell.
const SiteHome = "/nonexistent"

// SiteUserPrefix marks the accounts the panel creates for sites. Removal refuses
// any other name, so a human account can never be taken by a site's cleanup.
const SiteUserPrefix = "s_"

// EnsureSystemUser makes a site's account exist with exactly this uid and gid,
// with no home, no shell and no password. Like EnsureUser it refuses an account
// that exists with other numbers rather than moving numbers that already own files.
func (u *Ubuntu) EnsureSystemUser(ctx context.Context, name string, uid, gid int) error {
	if !strings.HasPrefix(name, SiteUserPrefix) {
		return fmt.Errorf("osdep: EnsureSystemUser: %q does not carry the site prefix %q", name, SiteUserPrefix)
	}
	return u.ensureAccount(ctx, "EnsureSystemUser", name, uid, gid, SiteHome)
}

// IDFree reports whether no account and no group already uses id. The site user
// allocator asks it before it hands out a number from the 20000–29999 range.
func (u *Ubuntu) IDFree(_ context.Context, id int) (bool, error) {
	users, err := readPasswd(u.passwdPath)
	if err != nil {
		return false, err
	}
	for _, have := range users {
		if have.uid == id {
			return false, nil
		}
	}
	groups, err := readGroups(u.groupPath)
	if err != nil {
		return false, err
	}
	for _, g := range groups {
		if g.gid == id {
			return false, nil
		}
	}
	return true, nil
}

// IsMember reports whether user is a supplementary member of group. A group that
// does not exist has no members.
func (u *Ubuntu) IsMember(_ context.Context, user, group string) (bool, error) {
	groups, err := readGroups(u.groupPath)
	if err != nil {
		return false, err
	}
	for _, g := range groups {
		if g.name != group {
			continue
		}
		for _, m := range g.members {
			if m == user {
				return true, nil
			}
		}
		return false, nil
	}
	return false, nil
}

// AddToGroup puts user into group as a supplementary member. A member already
// there is left alone. nginx's workers read a site's files through this group.
func (u *Ubuntu) AddToGroup(ctx context.Context, user, group string) error {
	member, err := u.IsMember(ctx, user, group)
	if err != nil || member {
		return err
	}
	return u.run.Run(ctx, "gpasswd", "-a", user, group)
}

// RemoveFromGroup takes user out of group. A user that is not a member is left alone.
func (u *Ubuntu) RemoveFromGroup(ctx context.Context, user, group string) error {
	member, err := u.IsMember(ctx, user, group)
	if err != nil || !member {
		return err
	}
	return u.run.Run(ctx, "gpasswd", "-d", user, group)
}

// RemoveSiteUser deletes a site's user and then its group. Both are optional: a
// user or group that is already gone is not an error, which lets a retried
// removal finish. A name without the site prefix is refused.
func (u *Ubuntu) RemoveSiteUser(ctx context.Context, name string) error {
	if !strings.HasPrefix(name, SiteUserPrefix) || strings.ContainsAny(name, ":\n/") {
		return fmt.Errorf("osdep: RemoveSiteUser: %q is not a site account", name)
	}
	users, err := readPasswd(u.passwdPath)
	if err != nil {
		return err
	}
	if _, ok := users[name]; ok {
		if err := u.run.Run(ctx, "userdel", name); err != nil {
			return err
		}
	}
	groups, err := readGroups(u.groupPath)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if g.name == name {
			return u.run.Run(ctx, "groupdel", name)
		}
	}
	return nil
}
