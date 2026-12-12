package du

import (
	"container/heap"
	"sort"
	"strings"
	"time"
)

// Usage is what a set of files counts for.
type Usage struct {
	// Bytes is allocated space: blocks the filesystem holds for the files.
	Bytes int64 `json:"bytes"`
	// Apparent is the logical size. It differs from Bytes for sparse files.
	Apparent int64 `json:"apparent"`
	// Files counts directory entries that are not folders.
	Files int64 `json:"files"`
}

func (u *Usage) add(o Usage) {
	u.Bytes += o.Bytes
	u.Apparent += o.Apparent
	u.Files += o.Files
}

// Node is one folder of the tree. Bytes and the rest cover the whole subtree.
// Children are only the folders kept by pruning; Bytes minus the children's
// Bytes is what sits directly in the folder or in folders that were pruned.
type Node struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Usage
	Dirs int64 `json:"dirs"`
	// Newest is the newest modification time in the subtree (unix seconds).
	Newest int64 `json:"newest"`
	// Owner is the panel owner this folder is tagged with (see Rule).
	Owner    string  `json:"owner"`
	Children []*Node `json:"children,omitempty"`
}

// FileEntry is one of the largest files on a scanned tree.
type FileEntry struct {
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Apparent int64  `json:"apparent"`
	Mtime    int64  `json:"mtime"`
}

// Rule tags every folder at or under Prefix with Owner. The most specific
// (longest) prefix wins; a folder with no matching rule inherits its parent's
// owner.
type Rule struct {
	Prefix string `json:"prefix"`
	Owner  string `json:"owner"`
}

// Owner names used when nothing else applies.
const OwnerOther = "other"

// Growth is how much one folder grew between two scans.
type Growth struct {
	Path   string `json:"path"`
	Before int64  `json:"before"`
	After  int64  `json:"after"`
	Delta  int64  `json:"delta"`
}

// Result is a finished scan of one root.
type Result struct {
	Root       string
	Mount      string
	MountTotal int64
	Usage
	Dirs     int64
	Skipped  int64
	Started  time.Time
	Finished time.Time
	Tree     *Node
	Largest  []FileEntry
	Owners   map[string]Usage
}

// Mount is one mounted filesystem, sized with statfs.
type Mount struct {
	Path   string `json:"path"`
	Device string `json:"device"`
	Type   string `json:"type"`
	Total  int64  `json:"total"`
	Used   int64  `json:"used"`
	Free   int64  `json:"free"`
}

// ownerOf returns the owner of path p: the longest rule prefix that contains it,
// or inherited when no rule matches. rules must be sorted longest prefix first.
func ownerOf(rules []Rule, p, inherited string) string {
	for _, r := range rules {
		if containsPath(r.Prefix, p) {
			return r.Owner
		}
	}
	return inherited
}

// containsPath reports whether p is prefix or lies under it, by path component.
func containsPath(prefix, p string) bool {
	if prefix == "/" {
		return strings.HasPrefix(p, "/")
	}
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

// sortRules orders rules longest prefix first, so ownerOf finds the most specific.
func sortRules(rules []Rule) []Rule {
	out := make([]Rule, len(rules))
	copy(out, rules)
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Prefix) > len(out[j].Prefix) })
	return out
}

// prune keeps the folders that matter: children below minBytes and everything
// past maxDepth are dropped (their bytes stay in the parent's totals).
func prune(n *Node, depth, maxDepth int, minBytes int64) {
	if depth >= maxDepth {
		n.Children = nil
		return
	}
	kept := n.Children[:0]
	for _, c := range n.Children {
		if c.Bytes < minBytes {
			continue
		}
		prune(c, depth+1, maxDepth, minBytes)
		kept = append(kept, c)
	}
	n.Children = kept
	if len(kept) == 0 {
		n.Children = nil
	}
}

// Find returns the node at path p in the tree, or nil. Paths are absolute.
func Find(root *Node, p string) *Node {
	if root == nil {
		return nil
	}
	if p == root.Path {
		return root
	}
	for _, c := range root.Children {
		if containsPath(c.Path, p) {
			return Find(c, p)
		}
	}
	return nil
}

// Subtree copies n with its children cut off below depth levels (depth 1 keeps
// the direct children only). It is what the API returns for one folder.
func Subtree(n *Node, depth int) *Node {
	if n == nil {
		return nil
	}
	c := *n
	c.Children = nil
	if depth > 0 {
		for _, k := range n.Children {
			c.Children = append(c.Children, Subtree(k, depth-1))
		}
	}
	return &c
}

// Diff compares two trees and returns the folders that grew, largest growth
// first, at most limit of them. A folder missing from the old tree counts from
// zero.
func Diff(before, after *Node, limit int) []Growth {
	old := map[string]int64{}
	flatten(before, func(n *Node) { old[n.Path] = n.Bytes })
	var out []Growth
	flatten(after, func(n *Node) {
		b := old[n.Path]
		if d := n.Bytes - b; d > 0 {
			out = append(out, Growth{Path: n.Path, Before: b, After: n.Bytes, Delta: d})
		}
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Delta > out[j].Delta })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func flatten(n *Node, visit func(*Node)) {
	if n == nil {
		return
	}
	visit(n)
	for _, c := range n.Children {
		flatten(c, visit)
	}
}

// topFiles keeps the k largest files seen, as a min-heap on Bytes.
type topFiles struct {
	k    int
	list fileHeap
}

type fileHeap []FileEntry

func (h fileHeap) Len() int           { return len(h) }
func (h fileHeap) Less(i, j int) bool { return h[i].Bytes < h[j].Bytes }
func (h fileHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *fileHeap) Push(x any)        { *h = append(*h, x.(FileEntry)) }
func (h *fileHeap) Pop() any          { o := *h; x := o[len(o)-1]; *h = o[:len(o)-1]; return x }
func (t *topFiles) full() bool        { return len(t.list) >= t.k }
func (t *topFiles) floor() int64      { return t.list[0].Bytes }

// offer keeps f if it is among the k largest. The path is only built by the
// caller when offer is likely to keep it: see wants.
func (t *topFiles) offer(f FileEntry) {
	if t.k <= 0 {
		return
	}
	if len(t.list) < t.k {
		heap.Push(&t.list, f)
		return
	}
	if f.Bytes > t.floor() {
		t.list[0] = f
		heap.Fix(&t.list, 0)
	}
}

// wants reports whether a file of b bytes could enter the list.
func (t *topFiles) wants(b int64) bool {
	return t.k > 0 && (!t.full() || b > t.floor())
}

// sorted returns the kept files, largest first.
func (t *topFiles) sorted() []FileEntry {
	out := make([]FileEntry, len(t.list))
	copy(out, t.list)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out
}
