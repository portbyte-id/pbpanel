package nginx

import (
	"slices"
	"strings"
)

// A site's managed parts are rewritten whenever a panel action touches them, and
// again at every daemon start. Replacing a part whole would throw away what the
// operator added to it (a proxy_read_timeout in a route's location, a tuned
// ssl_session_cache), so the merge functions here change only the directives the
// action owns and leave every other line, comment and blank line as it was.
//
// The text is read with a small statement parser, not a full nginx parser: a
// statement is a directive that ends in `;`, or a block whose header ends in `{`
// and whose closing `}` stands alone on its line. Anything the parser cannot
// place that way is carried through verbatim.

type stmtKind int

const (
	kText  stmtKind = iota // a comment or blank line
	kDir                   // a directive, or text the parser keeps opaque
	kBlock                 // a block with a header line, children and a closing line
)

type stmt struct {
	kind  stmtKind
	lines []string // the directive's lines, or the block's header
	kids  []stmt   // a block's statements
	tail  string   // a block's closing line
}

// scanLine returns the characters of line that give the config its shape (`;`,
// `{`, `}` outside quotes, comments and ${variable}), and the line without its
// trailing comment.
func scanLine(line string) (shape []byte, code string) {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			switch c {
			case '\\':
				i++
			case quote:
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t'):
			return shape, line[:i]
		case c == '{' && i > 0 && line[i-1] == '$':
			for i < len(line) && line[i] != '}' {
				i++
			}
		case c == ';' || c == '{' || c == '}':
			shape = append(shape, c)
		}
	}
	return shape, line
}

func splitLines(b []byte) []string {
	return strings.Split(strings.TrimRight(string(b), "\r\n"), "\n")
}

func parseStmts(lines []string) []stmt {
	var out []stmt
	for i := 0; i < len(lines); {
		if t := strings.TrimSpace(lines[i]); t == "" || t[0] == '#' {
			out = append(out, stmt{lines: lines[i : i+1]})
			i++
			continue
		}
		start, open, end, depth := i, -1, -1, 0
	scan:
		for ; i < len(lines); i++ {
			shape, _ := scanLine(lines[i])
			for _, c := range shape {
				switch c {
				case '{':
					if depth == 0 {
						open = i
					}
					depth++
				case '}':
					depth--
					if depth == 0 {
						end = i
						break scan
					}
				case ';':
					if depth == 0 {
						end = i
						break scan
					}
				}
			}
		}
		if end < 0 {
			out = append(out, stmt{lines: lines[start:]})
			break
		}
		i = end + 1
		if open >= 0 && open < end {
			hs, hcode := scanLine(lines[open])
			_, tcode := scanLine(lines[end])
			if len(hs) > 0 && hs[len(hs)-1] == '{' && strings.HasSuffix(strings.TrimSpace(hcode), "{") && strings.TrimSpace(tcode) == "}" {
				out = append(out, stmt{kind: kBlock, lines: lines[start : open+1], kids: parseStmts(lines[open+1 : end]), tail: lines[end]})
				continue
			}
		}
		out = append(out, stmt{kind: kDir, lines: lines[start : end+1]})
	}
	return out
}

func (s stmt) emit(dst []string) []string {
	dst = append(dst, s.lines...)
	if s.kind == kBlock {
		dst = emitAll(dst, s.kids)
		dst = append(dst, s.tail)
	}
	return dst
}

func emitAll(dst []string, list []stmt) []string {
	for _, s := range list {
		dst = s.emit(dst)
	}
	return dst
}

func joinStmts(list []stmt) []byte {
	return []byte(strings.Join(emitAll(nil, list), "\n") + "\n")
}

// repeatable names a directive that may appear several times in one block; its
// first argument tells the occurrences apart.
var repeatable = map[string]bool{"ssl_conf_command": true, "proxy_set_header": true, "fastcgi_param": true, "add_header": true, "set": true}

// key identifies a statement among its siblings: a directive's name (and first
// argument, for a repeatable one), or a block's header with spacing squeezed.
func (s stmt) key() string {
	if s.kind == kText {
		return ""
	}
	_, code := scanLine(s.lines[0])
	f := strings.Fields(strings.TrimSuffix(strings.TrimSpace(code), "{"))
	if len(f) == 0 {
		return ""
	}
	if s.kind == kBlock {
		return strings.Join(f, " ")
	}
	f[0] = strings.TrimSuffix(f[0], ";")
	if repeatable[f[0]] && len(f) > 1 {
		return f[0] + " " + strings.TrimSuffix(f[1], ";")
	}
	return f[0]
}

// norm is the statement's text with comments dropped and spacing squeezed, for
// telling whether two spellings say the same thing.
func (s stmt) norm() string {
	var parts []string
	for _, l := range s.emit(nil) {
		_, code := scanLine(l)
		parts = append(parts, strings.Fields(code)...)
	}
	return strings.Join(parts, " ")
}

func indentOf(l string) string { return l[:len(l)-len(strings.TrimLeft(l, " \t"))] }

// reindent moves lines so the first one starts with indent.
func reindent(lines []string, to string) []string {
	if len(lines) == 0 {
		return nil
	}
	from := indentOf(lines[0])
	out := make([]string, len(lines))
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		out[i] = to + strings.TrimPrefix(l, from)
	}
	return out
}

func moved(s stmt, indent string) stmt {
	return stmt{kind: kDir, lines: reindent(s.emit(nil), indent)}
}

func hasStmt(list []stmt, kind stmtKind, key string) bool { return find(list, kind, key) >= 0 }

func find(list []stmt, kind stmtKind, key string) int {
	for i, s := range list {
		if s.kind == kind && s.key() == key {
			return i
		}
	}
	return -1
}

func hasCode(list []stmt) bool {
	for _, s := range list {
		if s.kind != kText {
			return true
		}
	}
	return false
}

// childIndent is the indentation a block's statements use.
func (s stmt) childIndent() string {
	for _, k := range s.kids {
		if k.kind != kText {
			return indentOf(k.lines[0])
		}
	}
	return indentOf(s.lines[0]) + "    "
}

// spec says which directives a merge owns: the directive keys to keep in step at
// this level, and, per block header, the same for the block's statements.
type spec struct {
	dirs   []string
	blocks map[string]spec
}

func (sp spec) owns(key string) bool {
	return slices.Contains(sp.dirs, key)
}

// syncStmts brings the directives sp owns in have in line with want. A directive
// that already says the same is left byte for byte; one that is missing is
// added at the end of its block, and a whole block that is missing is added.
func syncStmts(have, want []stmt, sp spec, indent string) []stmt {
	out := append([]stmt(nil), have...)
	for _, w := range want {
		k := w.key()
		switch {
		case w.kind == kDir && sp.owns(k):
			if i := find(out, kDir, k); i >= 0 {
				if out[i].norm() != w.norm() {
					out[i] = moved(w, indentOf(out[i].lines[0]))
				}
			} else {
				out = append(out, moved(w, indent))
			}
		case w.kind == kBlock:
			sub, ok := sp.blocks[k]
			if !ok {
				continue
			}
			if i := find(out, kBlock, k); i >= 0 {
				e := out[i]
				e.kids = syncStmts(e.kids, w.kids, sub, e.childIndent())
				out[i] = e
			} else {
				out = append(out, moved(w, indent))
			}
		}
	}
	return out
}

// MergeBlock returns the body a managed block should hold after the panel changed
// the part it owns. have is what the block holds now (without the indentation of
// its marker lines) and fresh is what a clean render would hold. Only the
// directives the panel owns are taken from fresh; an operator's other lines stay.
// When have is empty, or has none of the part's directives, fresh is returned
// whole.
func MergeBlock(name string, have, fresh []byte) []byte {
	h, w := parseStmts(splitLines(have)), parseStmts(splitLines(fresh))
	if !hasCode(h) {
		return fresh
	}
	var sp spec
	switch name {
	case BlockNames:
		sp = spec{dirs: []string{"server_name"}}
	case BlockListen:
		if !hasStmt(h, kDir, "listen") {
			return fresh
		}
		return have
	case BlockACME:
		sp = spec{blocks: map[string]spec{"location ^~ /.well-known/acme-challenge/": {dirs: []string{"root"}}}}
	case BlockPHP:
		sp = spec{blocks: map[string]spec{
			"location /":        {dirs: []string{"try_files"}},
			`location ~ \.php$`: {dirs: []string{"fastcgi_pass"}},
		}}
	case BlockTLS:
		return mergeTLS(h, w, fresh)
	default:
		return fresh
	}
	return joinStmts(syncStmts(h, w, sp, ""))
}

// Lines the panel itself wrote into every site's TLS block before the cipher
// suites became a global setting. They are removed when found exactly as
// written, so a site starts following the setting; a line the operator changed
// is theirs and stays.
var legacyTLSLines = map[string]bool{
	"ssl_conf_command Ciphersuites TLS_CHACHA20_POLY1305_SHA256:TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384;":                                                                                  true,
	"ssl_ciphers ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305:ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384;": true,
	"ssl_prefer_server_ciphers on;":              true,
	"ssl_conf_command Options PrioritizeChaCha;": true,
}

const legacyTLSComment = "# ChaCha20 first. A client without AES in hardware runs ChaCha20 several times\n" +
	"# faster than AES-GCM, and one with it is not made slower: the suites differ only\n" +
	"# in the bulk cipher, so a client that prefers AES still gets it. TLS 1.3 ignores\n" +
	"# ssl_ciphers, so its order comes from ssl_conf_command Ciphersuites; for TLS 1.2\n" +
	"# PrioritizeChaCha makes OpenSSL take the server's order when the client ranks\n" +
	"# ChaCha20 lower than AES, and it acts only with ssl_prefer_server_ciphers on.\n" +
	"# ssl_conf_command needs nginx 1.19.4+ on OpenSSL 1.1.1+, which every build the\n" +
	"# panel makes is."

func mergeTLS(have, want []stmt, fresh []byte) []byte {
	if !hasStmt(have, kDir, "ssl_certificate") || !hasStmt(want, kDir, "ssl_certificate") {
		return fresh
	}
	have = stripLegacyTLS(have)
	have = syncStmts(have, want, spec{dirs: []string{"ssl_certificate", "ssl_certificate_key"}}, "")
	have = syncRedirect(have, want)
	return joinStmts(have)
}

func isBlank(s stmt) bool { return s.kind == kText && strings.TrimSpace(s.lines[0]) == "" }

func stripLegacyTLS(list []stmt) []stmt {
	comment := map[string]bool{}
	for l := range strings.SplitSeq(legacyTLSComment, "\n") {
		comment[l] = true
	}
	var out []stmt
	removed := false
	for _, s := range list {
		drop := false
		switch s.kind {
		case kDir:
			drop = len(s.lines) == 1 && legacyTLSLines[strings.Join(strings.Fields(s.lines[0]), " ")]
		case kText:
			drop = comment[strings.TrimSpace(s.lines[0])]
		}
		if drop {
			removed = true
			continue
		}
		out = append(out, s)
	}
	if !removed {
		return list
	}
	// Blank lines that met where the legacy lines were become one.
	var tidy []stmt
	for _, s := range out {
		if isBlank(s) && len(tidy) > 0 && isBlank(tidy[len(tidy)-1]) {
			continue
		}
		tidy = append(tidy, s)
	}
	return tidy
}

func mentionsRedirect(s stmt) bool {
	return s.kind != kText && strings.Contains(strings.Join(s.emit(nil), "\n"), "pb_https_redirect")
}

// syncRedirect makes the HTTP-to-HTTPS redirect in have match want: added when
// the certificate asks for it, removed when it no longer does, and left alone
// when it already says the same.
func syncRedirect(have, want []stmt) []stmt {
	var wantGroup, haveGroup []stmt
	for _, s := range want {
		if mentionsRedirect(s) {
			wantGroup = append(wantGroup, s)
		}
	}
	pos := -1
	var kept []stmt
	for _, s := range have {
		if mentionsRedirect(s) {
			if pos < 0 {
				pos = len(kept)
			}
			haveGroup = append(haveGroup, s)
			continue
		}
		kept = append(kept, s)
	}
	if norms(haveGroup) == norms(wantGroup) {
		return have
	}
	if len(wantGroup) == 0 {
		return kept
	}
	group := append([]stmt{{lines: []string{""}}}, wantGroup...)
	if pos < 0 {
		return append(kept, group...)
	}
	return append(kept[:pos:pos], append(group, kept[pos:]...)...)
}

func norms(list []stmt) string {
	parts := make([]string, len(list))
	for i, s := range list {
		parts[i] = s.norm()
	}
	return strings.Join(parts, "\n")
}

// locationPath is the path of a plain prefix location block (`location /api {`
// or `location ^~ /api {`), the two forms a proxy route is written in.
func locationPath(s stmt) (string, bool) {
	if s.kind != kBlock {
		return "", false
	}
	f := strings.Fields(s.key())
	switch {
	case len(f) == 2 && f[0] == "location":
		return f[1], true
	case len(f) == 3 && f[0] == "location" && f[1] == "^~":
		return f[2], true
	}
	return "", false
}

// routeComment reports whether s is the comment the panel writes above a route's
// location, and which path it names.
func routeComment(s stmt) (string, bool) {
	if s.kind != kText {
		return "", false
	}
	rest, ok := strings.CutPrefix(strings.TrimSpace(s.lines[0]), "# ")
	if !ok {
		return "", false
	}
	p, _, ok := strings.Cut(rest, " -> ")
	if !ok || !strings.HasPrefix(p, "/") {
		return "", false
	}
	return p, true
}

// MergeProxy returns the proxy include after the routes in fresh (a clean render)
// replaced the ones in have. A route that is still there keeps everything the
// operator put in its location and gets only its proxy_pass (and the comment
// above it) brought up to date; a new route is added whole; a route the panel
// wrote that is gone is removed. A location the operator wrote themselves, which
// has no panel comment above it, is never touched.
func MergeProxy(have, fresh []byte) []byte {
	h, w := parseStmts(splitLines(have)), parseStmts(splitLines(fresh))
	hasLocation := false
	for _, s := range h {
		if _, ok := locationPath(s); ok {
			hasLocation = true
		}
	}
	if !hasLocation {
		if hasCode(h) {
			// Operator-owned content and no route of ours: keep it, add the routes.
			return joinStmts(append(h, routesOf(w, nil)...))
		}
		return fresh
	}

	wantAt := map[string]int{}
	for i, s := range w {
		if p, ok := locationPath(s); ok {
			wantAt[p] = i
		}
	}
	seen := map[string]bool{}
	var out []stmt
	for _, s := range h {
		p, ok := locationPath(s)
		if !ok {
			out = append(out, s)
			continue
		}
		above := -1
		if n := len(out); n > 0 {
			if cp, isRoute := routeComment(out[n-1]); isRoute && cp == p {
				above = n - 1
			}
		}
		wi, wanted := wantAt[p]
		switch {
		case wanted:
			seen[p] = true
			if above >= 0 && wi > 0 {
				if _, c := routeComment(w[wi-1]); c {
					out[above] = w[wi-1]
				}
			}
			out = append(out, withProxyPass(s, w[wi]))
		case above >= 0:
			out = out[:above] // a route of ours that was removed
		default:
			out = append(out, s)
		}
	}
	out = append(out, routesOf(w, seen)...)
	if !hasCode(out) {
		return fresh
	}
	return joinStmts(out)
}

// routesOf returns the route locations of a clean render, each with its comment,
// except the paths in skip.
func routesOf(w []stmt, skip map[string]bool) []stmt {
	var out []stmt
	for i, s := range w {
		p, ok := locationPath(s)
		if !ok || skip[p] {
			continue
		}
		if i > 0 {
			if _, c := routeComment(w[i-1]); c {
				out = append(out, w[i-1])
			}
		}
		out = append(out, s)
	}
	return out
}

// withProxyPass returns the location have with its proxy_pass taken from want.
func withProxyPass(have, want stmt) stmt {
	i := find(want.kids, kDir, "proxy_pass")
	if i < 0 {
		return have
	}
	pass := want.kids[i]
	e := have
	e.kids = append([]stmt(nil), have.kids...)
	if j := find(e.kids, kDir, "proxy_pass"); j >= 0 {
		if e.kids[j].norm() != pass.norm() {
			e.kids[j] = moved(pass, indentOf(e.kids[j].lines[0]))
		}
		return e
	}
	e.kids = append([]stmt{moved(pass, e.childIndent())}, e.kids...)
	return e
}

// BlockBody returns what the named block holds, without the indentation of its
// marker lines, and whether the block is there.
func BlockBody(content []byte, name string) ([]byte, bool) {
	lines := strings.Split(string(content), "\n")
	begin, end, ok := findBlock(lines, name)
	if !ok {
		return nil, false
	}
	indent := indentOf(lines[begin])
	inner := make([]string, 0, end-begin)
	for _, l := range lines[begin+1 : end] {
		inner = append(inner, strings.TrimPrefix(l, indent))
	}
	return []byte(strings.Join(inner, "\n")), true
}
