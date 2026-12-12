package du

import (
	"testing"
)

func TestOwnerOfPicksTheLongestPrefix(t *testing.T) {
	rules := sortRules([]Rule{
		{Prefix: "/www/panel", Owner: "panel"},
		{Prefix: "/www/panel/logs", Owner: "panel:logs"},
		{Prefix: "/www", Owner: "www"},
	})
	cases := map[string]string{
		"/www/panel/logs/x.log": "panel:logs",
		"/www/panel/db":         "panel",
		"/www/sites/a":          "www",
		"/www/panelish":         "www", // not a folder under /www/panel
		"/srv":                  "inherited",
	}
	for p, want := range cases {
		if got := ownerOf(rules, p, "inherited"); got != want {
			t.Errorf("ownerOf(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestPruneDropsSmallFoldersIntoTheParentTotal(t *testing.T) {
	big := &Node{Path: "/r/big", Usage: Usage{Bytes: 900}}
	small := &Node{Path: "/r/small", Usage: Usage{Bytes: 5}}
	root := &Node{Path: "/r", Usage: Usage{Bytes: 905}, Children: []*Node{big, small}}
	prune(root, 0, 12, 10)
	if len(root.Children) != 1 || root.Children[0] != big {
		t.Fatalf("children after prune = %+v, want only big", root.Children)
	}
	if root.Bytes != 905 {
		t.Fatalf("parent total changed by pruning: %d", root.Bytes)
	}
}

func TestPruneStopsAtMaxDepth(t *testing.T) {
	leaf := &Node{Path: "/r/a/b", Usage: Usage{Bytes: 100}}
	mid := &Node{Path: "/r/a", Usage: Usage{Bytes: 100}, Children: []*Node{leaf}}
	root := &Node{Path: "/r", Usage: Usage{Bytes: 100}, Children: []*Node{mid}}
	prune(root, 0, 1, 0)
	if len(root.Children) != 1 || root.Children[0].Children != nil {
		t.Fatalf("depth 1 should keep folder a without its children: %+v", root.Children)
	}
}

func TestFindAndSubtree(t *testing.T) {
	leaf := &Node{Path: "/r/a/b", Usage: Usage{Bytes: 7}}
	mid := &Node{Path: "/r/a", Usage: Usage{Bytes: 7}, Children: []*Node{leaf}}
	root := &Node{Path: "/r", Usage: Usage{Bytes: 7}, Children: []*Node{mid}}
	if got := Find(root, "/r/a/b"); got != leaf {
		t.Fatalf("Find(/r/a/b) = %v", got)
	}
	if Find(root, "/r/zz") != nil {
		t.Fatal("Find returned a node for a path that is not in the tree")
	}
	cut := Subtree(root, 1)
	if len(cut.Children) != 1 || cut.Children[0].Children != nil {
		t.Fatalf("Subtree depth 1 kept grandchildren: %+v", cut.Children)
	}
	// The copy must not alias the original's children.
	cut.Children[0].Bytes = 999
	if mid.Bytes == 999 {
		t.Fatal("Subtree shares nodes with the original tree")
	}
}

func TestDiffListsGrowthLargestFirst(t *testing.T) {
	oldRoot := &Node{Path: "/r", Usage: Usage{Bytes: 300}, Children: []*Node{
		{Path: "/r/logs", Usage: Usage{Bytes: 100}},
		{Path: "/r/cache", Usage: Usage{Bytes: 200}},
	}}
	newRoot := &Node{Path: "/r", Usage: Usage{Bytes: 600}, Children: []*Node{
		{Path: "/r/logs", Usage: Usage{Bytes: 150}},
		{Path: "/r/cache", Usage: Usage{Bytes: 400}},
		{Path: "/r/new", Usage: Usage{Bytes: 40}},
	}}
	got := Diff(oldRoot, newRoot, 10)
	if len(got) != 4 {
		t.Fatalf("Diff returned %d entries, want 4 (root, logs, cache, new): %+v", len(got), got)
	}
	// The root grew by 300 in total, more than the cache's 200.
	if got[0].Path != "/r" || got[0].Delta != 300 {
		t.Fatalf("largest growth = %+v, want /r +300", got[0])
	}
	if got[1].Path != "/r/cache" || got[1].Delta != 200 {
		t.Fatalf("second growth = %+v, want /r/cache +200", got[1])
	}
	if last := got[len(got)-1]; last.Path != "/r/new" || last.Before != 0 {
		t.Fatalf("a new folder should count from zero: %+v", last)
	}
	if n := len(Diff(oldRoot, newRoot, 2)); n != 2 {
		t.Fatalf("limit ignored: %d entries", n)
	}
}

func TestTopFilesKeepsTheLargest(t *testing.T) {
	top := &topFiles{k: 3}
	for i, b := range []int64{5, 50, 1, 70, 20, 90} {
		if top.wants(b) {
			top.offer(FileEntry{Path: string(rune('a' + i)), Bytes: b})
		}
	}
	got := top.sorted()
	want := []int64{90, 70, 50}
	if len(got) != 3 {
		t.Fatalf("kept %d files, want 3", len(got))
	}
	for i, w := range want {
		if got[i].Bytes != w {
			t.Fatalf("sorted sizes = %v, want %v", got, want)
		}
	}
}

func TestValidRootRefusesVirtualFilesystemsAndRelativePaths(t *testing.T) {
	for _, bad := range []string{"", "relative", "/proc", "/proc/1", "/sys/fs", "/dev", "/run/x", "/a\x00b"} {
		if _, err := ValidRoot(bad); err == nil {
			t.Errorf("ValidRoot(%q) accepted a root the explorer must not scan", bad)
		}
	}
	if got, err := ValidRoot("/www/services/sites/../sites/"); err != nil || got != "/www/services/sites" {
		t.Errorf("ValidRoot cleaned path = %q, %v", got, err)
	}
}

func TestParseHumanAndJournalSize(t *testing.T) {
	if n, err := parseHuman("1.5G"); err != nil || n != 3<<29 {
		t.Errorf("parseHuman(1.5G) = %d, %v", n, err)
	}
	if n, err := parseHuman("512.0M"); err != nil || n != 512<<20 {
		t.Errorf("parseHuman(512.0M) = %d, %v", n, err)
	}
	n, err := parseJournalSize("Archived and active journals take up 2.0G in the file system.")
	if err != nil || n != 2<<30 {
		t.Errorf("parseJournalSize = %d, %v", n, err)
	}
	if _, err := parseJournalSize("nothing here"); err == nil {
		t.Error("parseJournalSize accepted output without a size")
	}
}
