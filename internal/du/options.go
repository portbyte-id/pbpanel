package du

// Progress is a running count reported while a scan works.
type Progress struct {
	Dirs  int64
	Files int64
	Bytes int64
}

// Options tune one scan. The zero value is a usable default.
type Options struct {
	// Rules tag folders with owners. Longest prefix wins.
	Rules []Rule
	// Skip lists absolute folder paths the walk does not enter, such as the
	// Docker data directory, which the Docker API accounts for instead.
	Skip []string
	// MinBytes prunes folders smaller than this from the tree. Zero means one
	// thousandth of the mount's total size.
	MinBytes int64
	// MaxDepth bounds the stored tree. Zero means 12; a negative value keeps no
	// children (totals only).
	MaxDepth int
	// TopFiles is how many largest files to keep. Zero means 100.
	TopFiles int
	// Progress, when set, receives a snapshot every few thousand entries.
	Progress func(Progress)
}
