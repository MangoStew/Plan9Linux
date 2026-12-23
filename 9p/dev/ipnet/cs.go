package ipnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"plan9linux/9p/srv9p"
)

var errCsTranslate = &srv9p.Error{Plan9: "cs: can't translate address", Errno: syscall.ENOENT}

// Plan 9 service names missing from /etc/services on Linux.
var plan9Ports = map[string]string{
	"9fs": "564", "ticket": "567", "exportfs": "17007", "rcpu": "17019",
	"cpu": "17013", "venti": "17034", "styx": "6666",
}

// cs answers "net!host!service" with "<mount>/<proto>/clone addr!port" lines,
// one per address, like ndb/cs. net may be "net" (meaning tcp, then udp).
func (n *Net) cs(ctx context.Context, q string) ([]string, error) {
	f := strings.Split(strings.TrimSpace(q), "!")
	if len(f) < 2 || len(f) > 3 {
		return nil, errCsTranslate
	}
	protos := []string{f[0]}
	if f[0] == "net" {
		protos = []string{"tcp", "udp"}
	}
	host, svc := f[1], ""
	if len(f) == 3 {
		svc = f[2]
	}
	var out []string
	for _, pn := range protos {
		if n.proto(pn) == nil {
			continue
		}
		port, err := n.port(ctx, pn, svc)
		if err != nil {
			continue
		}
		clone := fmt.Sprintf("%s/%s/clone", n.mount, pn)
		if host == "*" { // announce form
			out = append(out, fmt.Sprintf("%s %s\n", clone, port))
			continue
		}
		ips, err := n.lookup(ctx, host)
		if err != nil {
			continue
		}
		for _, ip := range ips {
			out = append(out, fmt.Sprintf("%s %s!%s\n", clone, ip, port))
		}
	}
	if len(out) == 0 {
		return nil, errCsTranslate
	}
	return out, nil
}

func (n *Net) port(ctx context.Context, network, svc string) (string, error) {
	if svc == "" {
		return "0", nil
	}
	if _, err := strconv.ParseUint(svc, 10, 16); err == nil {
		return svc, nil
	}
	if p, ok := plan9Ports[svc]; ok {
		return p, nil
	}
	p, err := n.res.LookupPort(ctx, network, svc)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(p), nil
}

// lookup returns addresses for host, IPv4 first (most networks still have
// working v4 even where v6 is configured but unroutable).
func (n *Net) lookup(ctx context.Context, host string) ([]string, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []string{ip.String()}, nil
	}
	addrs, err := n.res.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(addrs, func(i, j int) bool {
		return addrs[i].IP.To4() != nil && addrs[j].IP.To4() == nil
	})
	var out []string
	for _, a := range addrs {
		out = append(out, a.IP.String())
	}
	return out, nil
}

// dns answers "name type" queries like ndb/dns: lines "name type\tvalue".
// Types: ip, ipv6, mx, ns, cname, txt, ptr.
func (n *Net) dns(ctx context.Context, q string) ([]string, error) {
	f := strings.Fields(q)
	if len(f) == 1 {
		f = append(f, "ip")
	}
	if len(f) != 2 {
		return nil, errors.New("dns: bad query")
	}
	name, typ := strings.TrimSuffix(f[0], "."), f[1]
	var vals []string
	var err error
	switch typ {
	case "ip", "ipv6":
		var addrs []net.IPAddr
		addrs, err = n.res.LookupIPAddr(ctx, name)
		for _, a := range addrs {
			if (a.IP.To4() != nil) == (typ == "ip") {
				vals = append(vals, a.IP.String())
			}
		}
	case "mx":
		var mx []*net.MX
		mx, err = n.res.LookupMX(ctx, name)
		for _, m := range mx {
			vals = append(vals, fmt.Sprintf("%d %s", m.Pref, strings.TrimSuffix(m.Host, ".")))
		}
	case "ns":
		var ns []*net.NS
		ns, err = n.res.LookupNS(ctx, name)
		for _, s := range ns {
			vals = append(vals, strings.TrimSuffix(s.Host, "."))
		}
	case "cname":
		var c string
		c, err = n.res.LookupCNAME(ctx, name)
		vals = append(vals, strings.TrimSuffix(c, "."))
	case "txt":
		vals, err = n.res.LookupTXT(ctx, name)
	case "ptr":
		vals, err = n.res.LookupAddr(ctx, name)
		for i := range vals {
			vals[i] = strings.TrimSuffix(vals[i], ".")
		}
	default:
		return nil, errors.New("dns: unknown type " + typ)
	}
	if err != nil || len(vals) == 0 {
		return nil, &srv9p.Error{Plan9: "dns: name does not exist", Errno: syscall.ENOENT}
	}
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = fmt.Sprintf("%s %s\t%s\n", name, typ, v)
	}
	return out, nil
}
