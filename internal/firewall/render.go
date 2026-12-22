package firewall

import (
	"fmt"
	"sort"
	"strings"
)

// Chains the panel owns. The renderer emits lines for these and for the single jump
// from INPUT, and for nothing else.
const (
	ChainInput = "PANEL-INPUT"
	ChainBlock = "PANEL-BLOCK"
	// ChainForward filters traffic Docker publishes. It is jumped to from DOCKER-USER,
	// which Docker evaluates before its own rules, so the panel decides first.
	ChainForward = "PANEL-FORWARD"
)

// RenderInput is everything the renderer needs. It holds no state of its own.
type RenderInput struct {
	Rules     []Rule
	Blocklist []BlockEntry
	Allowlist []AllowEntry
	SSHPorts  []int
	PanelPort int
	// HookV4 and HookV6 add the jump from INPUT to PANEL-INPUT. The applier sets each only
	// when `iptables -C` says that family's jump is missing, so repeated applies never stack it.
	HookV4, HookV6 bool
	// BanSets adds the line that drops addresses in the automatic-ban sets.
	BanSets bool
}

// Rendered holds the two iptables-restore inputs, applied with --noflush.
type Rendered struct {
	V4 string
	V6 string
}

type family int

const (
	fam4 family = iota
	fam6
)

// Render builds the IPv4 and IPv6 restore inputs. It validates nothing; callers
// validate rules on write, and Render skips disabled rules and entries of the other
// family. A rule with no source goes to both tables.
func Render(in RenderInput) Rendered {
	return Rendered{V4: renderFamily(in, fam4), V6: renderFamily(in, fam6)}
}

func renderFamily(in RenderInput, f family) string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }

	line("*filter")
	line(":%s - [0:0]", ChainInput)
	line(":%s - [0:0]", ChainBlock)
	line(":%s - [0:0]", ChainForward)
	line("-F %s", ChainInput)
	line("-F %s", ChainBlock)
	line("-F %s", ChainForward)

	// Automatic bans: one set lookup, however many addresses are banned.
	if in.BanSets {
		set := BanSet4
		if f == fam6 {
			set = BanSet6
		}
		line("-A %s -m set --match-set %s src -j DROP", ChainBlock, set)
	}

	// Blocklist chain.
	for _, e := range in.Blocklist {
		p, err := ParsePrefix(e.Addr)
		if err != nil || (p.Addr().Is4()) != (f == fam4) {
			continue
		}
		line("-A %s -s %s%s -j DROP", ChainBlock, p, commentArg(e.Comment))
	}

	// Built-in rules, generated and never stored.
	line("-A %s -i lo -j ACCEPT", ChainInput)
	// Allowed addresses come before the blocklist jump so a block never overrides them.
	for _, e := range in.Allowlist {
		p, err := ParsePrefix(e.Addr)
		if err != nil || (p.Addr().Is4()) != (f == fam4) {
			continue
		}
		line("-A %s -s %s%s -j ACCEPT", ChainInput, p, commentArg(e.Comment))
	}
	line("-A %s -j %s", ChainInput, ChainBlock)
	line("-A %s -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT", ChainInput)
	for _, t := range icmpTypes(f) {
		if f == fam4 {
			line("-A %s -p icmp --icmp-type %d -j ACCEPT", ChainInput, t)
		} else {
			line("-A %s -p ipv6-icmp --icmpv6-type %d -j ACCEPT", ChainInput, t)
		}
	}
	for _, p := range builtinPorts(in) {
		line("-A %s -p tcp --dport %d%s -j ACCEPT", ChainInput, p, commentArg("panel:builtin"))
	}

	// Web ports, always open: sites and ACME challenges need them.
	for _, w := range webPorts {
		line("-A %s -p %s --dport %d%s -j ACCEPT", ChainInput, w.proto, w.port, commentArg("panel:builtin"))
	}

	// User rules, in the order given.
	for _, r := range in.Rules {
		if !r.Enabled {
			continue
		}
		src := ""
		if r.Source != "" {
			p, err := ParsePrefix(r.Source)
			if err != nil || (p.Addr().Is4()) != (f == fam4) {
				continue
			}
			src = " -s " + p.String()
		}
		dport := fmt.Sprintf("%d", r.PortStart)
		if r.PortEnd != r.PortStart {
			dport = fmt.Sprintf("%d:%d", r.PortStart, r.PortEnd)
		}
		for _, proto := range protosOf(r.Protocol) {
			line("-A %s -p %s%s --dport %s%s -j ACCEPT", ChainInput, proto, src, dport, commentArg(r.Comment))
		}
	}

	line("-A %s -j DROP", ChainInput)

	renderForward(in, f, line)
	if (f == fam4 && in.HookV4) || (f == fam6 && in.HookV6) {
		line("-I INPUT 1 -j %s", ChainInput)
	}
	line("COMMIT")
	return b.String()
}

// icmpTypes lists the ICMP types that keep the host reachable and path MTU discovery
// working. IPv6 needs neighbour discovery or the host drops off its own link.
func icmpTypes(f family) []int {
	if f == fam4 {
		return []int{3, 8, 11, 12} // unreachable, echo request, time exceeded, parameter problem
	}
	return []int{1, 2, 3, 4, 128, 133, 134, 135, 136}
}

// portSpec is one protocol and port pair.
type portSpec struct {
	proto string
	port  int
}

// webPorts are opened by default: HTTP, HTTPS and QUIC (HTTP/3).
var webPorts = []portSpec{{"tcp", 80}, {"tcp", 443}, {"udp", 443}}

func builtinPorts(in RenderInput) []int {
	seen := map[int]bool{}
	var out []int
	for _, p := range append(append([]int{}, in.SSHPorts...), in.PanelPort) {
		if p >= 1 && p <= 65535 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out
}

func protosOf(p Protocol) []string {
	if p == ProtoBoth {
		return []string{"tcp", "udp"}
	}
	return []string{string(p)}
}

func commentArg(c string) string {
	if c == "" {
		return ""
	}
	return fmt.Sprintf(" -m comment --comment \"%s\"", c)
}

// renderForward fills ChainForward, which sees only forwarded traffic. A connection
// that was DNATed is judged by the port the client dialled (conntrack's original
// destination port), with the same allow, block and port rules as the host. Traffic
// that was not DNATed, such as container to container, returns untouched.
func renderForward(in RenderInput, f family, line func(string, ...any)) {
	c := ChainForward
	line("-A %s -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN", c)
	line("-A %s -j %s", c, ChainBlock)
	for _, e := range in.Allowlist {
		p, err := ParsePrefix(e.Addr)
		if err != nil || (p.Addr().Is4()) != (f == fam4) {
			continue
		}
		line("-A %s -s %s -j RETURN", c, p)
	}
	line("-A %s -m conntrack ! --ctstate DNAT -j RETURN", c)
	for _, p := range builtinPorts(in) {
		line("-A %s -p tcp -m conntrack --ctorigdstport %d -j RETURN", c, p)
	}
	for _, w := range webPorts {
		line("-A %s -p %s -m conntrack --ctorigdstport %d -j RETURN", c, w.proto, w.port)
	}
	for _, r := range in.Rules {
		if !r.Enabled {
			continue
		}
		src := ""
		if r.Source != "" {
			p, err := ParsePrefix(r.Source)
			if err != nil || (p.Addr().Is4()) != (f == fam4) {
				continue
			}
			src = " -s " + p.String()
		}
		dport := fmt.Sprintf("%d", r.PortStart)
		if r.PortEnd != r.PortStart {
			dport = fmt.Sprintf("%d:%d", r.PortStart, r.PortEnd)
		}
		for _, proto := range protosOf(r.Protocol) {
			line("-A %s -p %s%s -m conntrack --ctorigdstport %s -j RETURN", c, proto, src, dport)
		}
	}
	line("-A %s -j DROP", c)
}

// withForward adds ChainForward to a confirmed ruleset stored before the panel
// filtered Docker traffic. The rules come from the confirmed text, not from the
// stored tables, so edits the operator never applied stay out. Any other text is
// returned unchanged.
func withForward(text string) string {
	if text == "" || strings.Contains(text, ":"+ChainForward+" ") {
		return text
	}
	var allow []string
	var ports []string
	for l := range strings.SplitSeq(text, "\n") {
		body, ok := strings.CutPrefix(l, "-A "+ChainInput+" ")
		if !ok {
			continue
		}
		body, ok = strings.CutSuffix(body, " -j ACCEPT")
		if !ok {
			continue
		}
		body, _, _ = strings.Cut(body, " -m comment ")
		switch {
		case strings.HasPrefix(body, "-s "):
			allow = append(allow, body)
		case strings.HasPrefix(body, "-p ") && strings.Contains(body, " --dport "):
			ports = append(ports, strings.Replace(body, " --dport ", " -m conntrack --ctorigdstport ", 1))
		}
	}
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	forward := func() {
		c := ChainForward
		line("-A %s -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN", c)
		line("-A %s -j %s", c, ChainBlock)
		for _, a := range allow {
			line("-A %s %s -j RETURN", c, a)
		}
		line("-A %s -m conntrack ! --ctstate DNAT -j RETURN", c)
		for _, p := range ports {
			line("-A %s %s -j RETURN", c, p)
		}
		line("-A %s -j DROP", c)
	}
	done := false
	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if !done && (l == "COMMIT" || strings.HasPrefix(l, "-I INPUT ")) {
			forward()
			done = true
		}
		line("%s", l)
		switch l {
		case ":" + ChainBlock + " - [0:0]":
			line(":%s - [0:0]", ChainForward)
		case "-F " + ChainBlock:
			line("-F %s", ChainForward)
		}
	}
	return b.String()
}

// dockerSection cuts a ruleset down to what Docker traffic passes through:
// ChainForward and the blocklist it jumps to.
func dockerSection(text string) string {
	var b strings.Builder
	b.WriteString("*filter\n")
	for l := range strings.SplitSeq(text, "\n") {
		for _, c := range []string{ChainBlock, ChainForward} {
			if strings.HasPrefix(l, ":"+c+" ") || l == "-F "+c || strings.HasPrefix(l, "-A "+c+" ") {
				b.WriteString(l + "\n")
			}
		}
	}
	b.WriteString("COMMIT\n")
	return b.String()
}
