package sites

import "testing"

// Bulk maintenance (plan D9) on the test rig: one change turns many sites on or
// off, and one site that cannot take it stops the whole change. Behaviour under
// test: SetMaintMany in internal/sites/maint.go.

func bulkRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	for _, d := range []string{"a.test", "b.test"} {
		if _, err := r.m.Create(ctx, CreateInput{Domain: d, Kind: KindStatic}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestSetMaintManyOnThenOff(t *testing.T) {
	r := bulkRig(t)
	on, err := r.m.SetMaintMany(ctx, []string{"a.test", "b.test", "a.test"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(on) != 2 {
		t.Fatalf("want 2 sites (duplicates folded), got %d", len(on))
	}
	for _, st := range on {
		if st.Effective != "on" || len(st.Token) != 32 || !st.Attached {
			t.Fatalf("after bulk on: %+v", st)
		}
	}

	sum, err := r.m.MaintSummary(ctx)
	if err != nil || sum["a.test"] != "on" || sum["b.test"] != "on" || len(sum) != 2 {
		t.Fatalf("summary while on: %v err=%v", sum, err)
	}

	off, err := r.m.SetMaintMany(ctx, []string{"a.test", "b.test"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range off {
		if st.Effective != "off" || st.Token != "" {
			t.Fatalf("after bulk off: %+v", st)
		}
	}
}

func TestSetMaintManyIsAllOrNothing(t *testing.T) {
	r := bulkRig(t)
	if _, err := r.m.SetMaintMany(ctx, []string{"a.test", "nope.test"}, true); err == nil {
		t.Fatal("a bulk change with an unknown site was accepted")
	}
	st, err := r.m.Maint(ctx, "a.test")
	if err != nil {
		t.Fatal(err)
	}
	if st.Effective != "off" {
		t.Fatalf("a.test changed although the bulk change failed: %+v", st)
	}
}

func TestSetMaintManyNeedsSites(t *testing.T) {
	r := bulkRig(t)
	if _, err := r.m.SetMaintMany(ctx, nil, true); err == nil {
		t.Fatal("an empty bulk change was accepted")
	}
}
