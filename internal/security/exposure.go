package security

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/portbyte-id/server-panel/internal/firewall"
	"github.com/portbyte-id/server-panel/internal/sysinfo"
)

// Firewall is what the exposure checks read. *firewall.Service implements it.
type Firewall interface {
	State(ctx context.Context) (firewall.State, error)
	Rules(ctx context.Context) ([]firewall.Rule, error)
}

type exposureScanner struct {
	fw        Firewall
	listeners func() ([]sysinfo.Listener, error)
}

func (x *exposureScanner) Family() Family { return FamilyExposure }

// ephemeralFrom starts the ports the kernel hands to clients; a UDP socket up
// there is waiting for an answer, not serving.
const ephemeralFrom = 32768

func ruleCovers(r firewall.Rule, proto string, port int) bool {
	return r.Enabled && port >= r.PortStart && port <= r.PortEnd &&
		(r.Protocol == firewall.ProtoBoth || string(r.Protocol) == proto)
}

func (x *exposureScanner) Scan(ctx context.Context) (Result, error) {
	st, err := x.fw.State(ctx)
	if err != nil {
		return Result{}, err
	}
	rules, err := x.fw.Rules(ctx)
	if err != nil {
		return Result{}, err
	}
	listeners, err := x.listeners()
	if err != nil {
		return Result{}, err
	}
	var res Result
	add := func(check, target string, sev Severity, title string, evidence ...string) {
		res.Findings = append(res.Findings, Finding{Check: check, Target: target, Severity: sev, Title: title, Evidence: evidence})
	}
	if !st.Enabled {
		add("exposure.firewall_off", "-", High, "The panel firewall is off",
			"every listening port is reachable unless something outside this server filters it")
	} else if st.Dirty {
		add("exposure.firewall_dirty", "-", Low, "The firewall has changes that were not applied")
	}

	intended := func(proto string, port int) bool {
		switch {
		case proto == "tcp" && (slices.Contains(st.SSHPorts, port) || port == st.PanelPort || port == 80 || port == 443):
			return true
		case proto == "udp" && (port == 443 || port == 68 || port == 546): // HTTP/3 and the DHCP clients
			return true
		}
		return slices.ContainsFunc(rules, func(r firewall.Rule) bool { return ruleCovers(r, proto, port) })
	}

	public := map[string]sysinfo.Listener{}
	bound := map[string]bool{} // every listening proto/port, loopback too
	var order []string
	for _, l := range listeners {
		key := l.Proto + "/" + strconv.Itoa(l.Port)
		bound[key] = true
		if l.Addr.IsLoopback() || l.Addr.IsLinkLocalUnicast() || (l.Proto == "udp" && l.Port >= ephemeralFrom) {
			continue
		}
		if _, ok := public[key]; !ok {
			public[key] = l
			order = append(order, key)
		}
	}

	docker := map[string]bool{}
	for _, p := range st.DockerPorts {
		key := p.Protocol + "/" + strconv.Itoa(p.Port)
		// Published on loopback only: a listener exists and none is public.
		if _, ok := public[key]; !ok && bound[key] {
			continue
		}
		docker[key] = true
		add("exposure.docker_published", key, High, fmt.Sprintf("Container %s publishes port %d past the firewall", p.Container, p.Port),
			"Docker's rules are read before the panel's, so this port is open to everyone",
			fmt.Sprintf("publish it as 127.0.0.1:%d and reverse-proxy it instead", p.Port))
	}

	for _, key := range order {
		l := public[key]
		if docker[key] || intended(l.Proto, l.Port) {
			continue
		}
		who := l.Process
		if who == "" {
			who = "an unknown process"
		}
		ev := fmt.Sprintf("%s listens on %s %s port %d", who, l.Proto, l.Addr, l.Port)
		if st.Enabled {
			add("exposure.public_listener", key, Info, fmt.Sprintf("%s listens on %s, blocked by the firewall", who, key),
				ev, "bind it to 127.0.0.1 if only this server uses it")
		} else {
			add("exposure.public_listener", key, High, fmt.Sprintf("%s is reachable on %s", who, key),
				ev, "bind it to 127.0.0.1, or turn the firewall on")
		}
	}

	for _, r := range rules {
		if !r.Enabled || slices.ContainsFunc(listeners, func(l sysinfo.Listener) bool { return ruleCovers(r, l.Proto, l.Port) }) {
			continue
		}
		ports := strconv.Itoa(r.PortStart)
		if r.PortEnd != r.PortStart {
			ports += "-" + strconv.Itoa(r.PortEnd)
		}
		add("exposure.unused_rule", string(r.Protocol)+"/"+ports, Info, "A firewall rule opens a port nothing listens on",
			fmt.Sprintf("rule %s %s %s", r.Protocol, ports, r.Comment))
	}
	return res, nil
}
