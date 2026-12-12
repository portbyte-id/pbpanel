package php

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// PoolWarning is one saturation warning PHP-FPM wrote to the master's error log.
// MaxChildren means the pool reached pm.max_children and requests queue; Busy
// means FPM saw the pool "seems busy" and wanted more children.
type PoolWarning struct {
	At          time.Time
	Pool        string
	MaxChildren bool
	Busy        bool
}

// fpmWarning is "[12-Dec-2026 10:00:02] WARNING: [pool example] server reached
// pm.max_children setting (5), consider raising it".
var fpmWarning = regexp.MustCompile(`^\[(\d{2}-[A-Za-z]{3}-\d{4} \d{2}:\d{2}:\d{2})\] WARNING: \[pool ([^\]]+)\] (server reached pm\.max_children setting|seems busy)`)

const fpmTimeLayout = "02-Jan-2006 15:04:05"

// ParseSaturation reads one error-log line. It reports false for any other line.
func ParseSaturation(line string) (PoolWarning, bool) {
	m := fpmWarning.FindStringSubmatch(line)
	if m == nil {
		return PoolWarning{}, false
	}
	at, err := time.ParseInLocation(fpmTimeLayout, m[1], time.Local)
	if err != nil {
		return PoolWarning{}, false
	}
	w := PoolWarning{At: at, Pool: m[2]}
	if strings.HasPrefix(m[3], "server reached") {
		w.MaxChildren = true
	} else {
		w.Busy = true
	}
	return w, true
}

// saturationReadLimit bounds one poll so a huge error log cannot hold the poller
// for long; the rest is read on the next poll.
const saturationReadLimit = 1 << 20

// SaturationWatcher follows the FPM master's error log for saturation warnings.
// It remembers its offset, starts again from the top when the file shrinks
// (rotation), and only consumes complete lines.
type SaturationWatcher struct {
	file string
	off  int64
}

// NewSaturationWatcher watches file. It starts at the current end, so a daemon
// start does not count warnings from before it ran.
func NewSaturationWatcher(file string) *SaturationWatcher {
	w := &SaturationWatcher{file: file}
	if st, err := os.Stat(file); err == nil {
		w.off = st.Size()
	}
	return w
}

// Poll returns the warnings written since the last poll.
func (w *SaturationWatcher) Poll() ([]PoolWarning, error) {
	st, err := os.Stat(w.file)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if st.Size() < w.off {
		w.off = 0 // rotated or truncated
	}
	if st.Size() == w.off {
		return nil, nil
	}
	f, err := os.Open(w.file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(w.off, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, saturationReadLimit)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	chunk := buf[:n]
	last := strings.LastIndexByte(string(chunk), '\n')
	if last < 0 {
		return nil, nil // no complete line yet
	}
	var out []PoolWarning
	sc := bufio.NewScanner(strings.NewReader(string(chunk[:last])))
	for sc.Scan() {
		if pw, ok := ParseSaturation(sc.Text()); ok {
			out = append(out, pw)
		}
	}
	w.off += int64(last) + 1
	return out, nil
}
