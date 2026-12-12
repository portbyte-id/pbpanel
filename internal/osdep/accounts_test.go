package osdep

import (
	"context"
	"strings"
	"testing"
)

const siteGroups = "root:x:0:\nwww:x:1500:\ns_a_test:x:20001:www\ns_b:x:20002:\n"
const sitePasswd = "root:x:0:0:root:/root:/bin/bash\nwww:x:1500:1500::/www:/usr/sbin/nologin\ns_a_test:x:20001:20001::/nonexistent:/usr/sbin/nologin\n"

func TestIsMemberReadsSupplementaryMembers(t *testing.T) {
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, &fakeRunner{})
	ctx := context.Background()
	for _, tc := range []struct {
		user, group string
		want        bool
	}{
		{"www", "s_a_test", true},
		{"www", "s_b", false},
		{"www", "no_such_group", false},
	} {
		got, err := u.IsMember(ctx, tc.user, tc.group)
		if err != nil || got != tc.want {
			t.Errorf("IsMember(%s, %s) = %v, %v; want %v", tc.user, tc.group, got, err, tc.want)
		}
	}
}

func TestAddToGroupDoesNothingWhenAlreadyAMember(t *testing.T) {
	r := &fakeRunner{}
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, r)
	if err := u.AddToGroup(context.Background(), "www", "s_a_test"); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("AddToGroup ran %v for a member that was already there", r.names())
	}
	if err := u.AddToGroup(context.Background(), "www", "s_b"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.names(), "|"); !strings.Contains(got, "gpasswd") || !strings.Contains(got, "-a") {
		t.Fatalf("AddToGroup did not add www to s_b: %v", r.names())
	}
}

func TestRemoveFromGroupDoesNothingWhenNotAMember(t *testing.T) {
	r := &fakeRunner{}
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, r)
	if err := u.RemoveFromGroup(context.Background(), "www", "s_b"); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("RemoveFromGroup ran %v for a user that was not a member", r.names())
	}
	if err := u.RemoveFromGroup(context.Background(), "www", "s_a_test"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.names(), "|"); !strings.Contains(got, "gpasswd") || !strings.Contains(got, "-d") {
		t.Fatalf("RemoveFromGroup did not remove www from s_a_test: %v", r.names())
	}
}

func TestRemoveSiteUserRefusesAnAccountThatIsNotASiteAccount(t *testing.T) {
	r := &fakeRunner{}
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, r)
	for _, name := range []string{"www", "root", "s_a_test/../x"} {
		if err := u.RemoveSiteUser(context.Background(), name); err == nil {
			t.Errorf("RemoveSiteUser(%q) was accepted", name)
		}
	}
	if len(r.calls) != 0 {
		t.Fatalf("a refused removal still ran %v", r.names())
	}
}

func TestRemoveSiteUserDeletesTheUserThenItsGroup(t *testing.T) {
	r := &fakeRunner{}
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, r)
	if err := u.RemoveSiteUser(context.Background(), "s_a_test"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(r.names(), "|")
	if !strings.Contains(got, "userdel s_a_test") || !strings.Contains(got, "groupdel s_a_test") {
		t.Fatalf("RemoveSiteUser ran %v, want userdel then groupdel", r.names())
	}
	if strings.Index(got, "userdel") > strings.Index(got, "groupdel") {
		t.Fatalf("the group went before the user: %v", r.names())
	}
}

func TestRemoveSiteUserOfAnAbsentAccountIsNotAnError(t *testing.T) {
	r := &fakeRunner{}
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, r)
	if err := u.RemoveSiteUser(context.Background(), "s_gone"); err != nil {
		t.Fatalf("a retried removal must finish: %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("removing an absent account ran %v", r.names())
	}
}

func TestEnsureSystemUserHasNoHomeAndRefusesOtherNames(t *testing.T) {
	r := &fakeRunner{}
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, r)
	if err := u.EnsureSystemUser(context.Background(), "bob", 20010, 20010); err == nil {
		t.Fatal("a name without the site prefix was accepted")
	}
	if err := u.EnsureSystemUser(context.Background(), "s_new", 20010, 20010); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(r.names(), "|")
	if !strings.Contains(got, "/nonexistent") || !strings.Contains(got, "useradd") {
		t.Fatalf("EnsureSystemUser ran %v, want a useradd with home /nonexistent", r.names())
	}
	if strings.Contains(got, "/www") {
		t.Fatalf("a site user was given the panel's home: %v", r.names())
	}
}

func TestIDFreeSeesAccountsAndGroups(t *testing.T) {
	u := newTestUbuntu(t, ubuntuOSRelease, sitePasswd, siteGroups, &fakeRunner{})
	ctx := context.Background()
	for _, tc := range []struct {
		id   int
		want bool
	}{
		{1500, false}, // www's uid and gid
		{20001, false},
		{20002, false}, // a group with no user still holds the number
		{20005, true},
	} {
		got, err := u.IDFree(ctx, tc.id)
		if err != nil || got != tc.want {
			t.Errorf("IDFree(%d) = %v, %v; want %v", tc.id, got, err, tc.want)
		}
	}
}
