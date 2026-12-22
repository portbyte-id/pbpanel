package sysinfo

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Listener is a socket that accepts traffic.
type Listener struct {
	Proto   string     `json:"proto"` // tcp or udp
	Addr    netip.Addr `json:"addr"`
	Port    int        `json:"port"`
	PID     int        `json:"pid,omitempty"`
	Process string     `json:"process,omitempty"`
}

// Listeners reads the listening TCP and bound UDP sockets from a proc
// filesystem ("/proc") and names the process holding each.
func Listeners(proc string) ([]Listener, error) {
	root := os.DirFS(proc)
	var out []Listener
	var inodes []string
	for _, f := range []struct {
		name, proto, state string
		required           bool
	}{
		{"net/tcp", "tcp", "0A", true}, {"net/tcp6", "tcp", "0A", false},
		{"net/udp", "udp", "07", false}, {"net/udp6", "udp", "07", false},
	} {
		data, err := fs.ReadFile(root, f.name)
		if err != nil {
			if f.required {
				return nil, fmt.Errorf("sysinfo: read %s/%s: %w", proc, f.name, err)
			}
			continue // no IPv6, for instance
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		for sc.Scan() {
			// sl local remote state queues timer retrnsmt uid timeout inode
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 || fields[3] != f.state {
				continue
			}
			addr, port, ok := parseSocketAddr(fields[1])
			if !ok {
				continue
			}
			if _, remote, ok := parseSocketAddr(fields[2]); !ok || remote != 0 {
				continue // a connected UDP socket takes no new traffic
			}
			out = append(out, Listener{Proto: f.proto, Addr: addr, Port: port})
			inodes = append(inodes, fields[9])
		}
	}
	owners := socketOwners(proc)
	for i := range out {
		if pid, ok := owners[inodes[i]]; ok {
			out[i].PID = pid
			if name, err := fs.ReadFile(root, strconv.Itoa(pid)+"/comm"); err == nil {
				out[i].Process = strings.TrimSpace(string(name))
			}
		}
	}
	return out, nil
}

// parseSocketAddr decodes "0100007F:0035". The address is printed as host-order
// 32-bit words; every platform the panel ships on is little-endian.
func parseSocketAddr(s string) (netip.Addr, int, bool) {
	h, p, ok := strings.Cut(s, ":")
	if !ok {
		return netip.Addr{}, 0, false
	}
	port, err := strconv.ParseUint(p, 16, 16)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	b, err := hex.DecodeString(h)
	if err != nil || (len(b) != 4 && len(b) != 16) {
		return netip.Addr{}, 0, false
	}
	for i := 0; i+4 <= len(b); i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
	addr, ok := netip.AddrFromSlice(b)
	return addr.Unmap(), int(port), ok
}

// socketOwners maps a socket inode to a process holding it. Processes that
// vanish or cannot be read are skipped: the name is evidence, not the finding.
func socketOwners(proc string) map[string]int {
	owners := map[string]int{}
	entries, err := os.ReadDir(proc)
	if err != nil {
		return owners
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join(proc, e.Name(), "fd")
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(dir, fd.Name()))
			if err != nil {
				continue
			}
			if inode, ok := strings.CutPrefix(link, "socket:["); ok {
				inode = strings.TrimSuffix(inode, "]")
				if _, seen := owners[inode]; !seen {
					owners[inode] = pid
				}
			}
		}
	}
	return owners
}
