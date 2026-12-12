package sites

import (
	"errors"
	"strings"
	"testing"
)

// Behaviour of SetMaint on the test rig (sites_test.go): the switch changes only
// the pb:maint block and the two panel files, a rejected apply rolls back, and a
// hand-removed block is reported as detached.

func maintRig(t *testing.T) (*rig, string) {
	t.Helper()
	r := newRig(t)
	if _, err := r.m.Create(ctx, CreateInput{Domain: "a.test", Kind: KindStatic}); err != nil {
		t.Fatal(err)
	}
	return r, r.m.p.SiteFile("a.test")
}

func TestSetMaintOnOffKeepsOperatorEdits(t *testing.T) {
	r, site := maintRig(t)
	// An operator's own line, outside every panel block, must survive.
	content, _ := r.fs.ReadFile(site)
	edited := strings.Replace(string(content), "    access_log", "    # my own comment\n    access_log", 1)
	if err := r.fs.WriteFile(site, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: true, Allow: []string{"10.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if st.Effective != "on" || len(st.Token) != 32 {
		t.Fatalf("state after on: %+v", st)
	}
	after, _ := r.fs.ReadFile(site)
	if !strings.Contains(string(after), "# my own comment") || !strings.Contains(string(after), "return 503") {
		t.Fatalf("site file after on lacks the operator line or the block:\n%s", after)
	}
	if _, err := r.fs.ReadFile(r.m.p.MaintPage("a.test")); err != nil {
		t.Fatalf("page file not written: %v", err)
	}

	st, err = r.m.SetMaint(ctx, "a.test", MaintInput{Active: false})
	if err != nil {
		t.Fatal(err)
	}
	if st.Effective != "off" || st.Token != "" {
		t.Fatalf("state after off: %+v", st)
	}
	off, _ := r.fs.ReadFile(site)
	if !strings.Contains(string(off), "# my own comment") {
		t.Fatal("turning maintenance off rewrote the operator's line")
	}
	if strings.Contains(string(off), "return 503") {
		t.Fatal("the block still holds the maintenance switch after off")
	}
	if _, err := r.fs.ReadFile(r.m.p.MaintPage("a.test")); err == nil {
		t.Fatal("page file should be removed when maintenance is off")
	}
}

func TestSetMaintNewTokenEachWindow(t *testing.T) {
	r, _ := maintRig(t)
	first, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: false}); err != nil {
		t.Fatal(err)
	}
	second, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if first.Token == second.Token {
		t.Fatal("a new window must get a new bypass link")
	}
}

func TestSetMaintRejectsBadInput(t *testing.T) {
	r, _ := maintRig(t)
	cases := map[string]MaintInput{
		"allow":      {Active: true, Allow: []string{"nope"}},
		"open_paths": {Active: true, OpenPaths: []string{"/"}},
		"rotate":     {Active: false, RotateToken: true},
	}
	for field, in := range cases {
		_, err := r.m.SetMaint(ctx, "a.test", in)
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: want a ValidationError, got %v", field, err)
		}
	}
}

func TestSetMaintRollsBackOnApplyFailure(t *testing.T) {
	r, _ := maintRig(t)
	r.ap.err = errors.New("nginx -t failed")
	if _, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: true}); err == nil {
		t.Fatal("want the apply error")
	}
	st, err := r.m.Maint(ctx, "a.test")
	if err != nil {
		t.Fatal(err)
	}
	if st.Active || st.Effective != "off" {
		t.Fatalf("a failed apply must leave maintenance off, got %+v", st)
	}
}

func TestSetMaintDetachedWhenBlockRemovedByHand(t *testing.T) {
	r, site := maintRig(t)
	if _, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: true}); err != nil {
		t.Fatal(err)
	}
	content, _ := r.fs.ReadFile(site)
	cut := strings.Replace(string(content), "# >>> pb:maint", "", 1)
	cut = strings.Replace(cut, "# <<< pb:maint", "", 1)
	if err := r.fs.WriteFile(site, []byte(cut), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := r.m.SetMaint(ctx, "a.test", MaintInput{Active: false})
	if !errors.Is(err, ErrDetached) {
		t.Fatalf("want ErrDetached, got %v", err)
	}
}
