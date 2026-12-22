package srv9p

import (
	"fmt"
	"net"
	"os"
	"strings"
)

// Listen announces on a Plan 9 style address: unix!/path or tcp!host!port.
// A plain path is taken as a unix socket. A stale unix socket is replaced.
func Listen(addr string) (net.Listener, error) {
	f := strings.Split(addr, "!")
	switch {
	case len(f) == 1:
		f = []string{"unix", f[0]}
		fallthrough
	case f[0] == "unix" && len(f) == 2:
		os.Remove(f[1])
		return net.Listen("unix", f[1])
	case f[0] == "tcp" && len(f) == 3:
		return net.Listen("tcp", net.JoinHostPort(f[1], f[2]))
	}
	return nil, fmt.Errorf("bad address %q (want unix!/path or tcp!host!port)", addr)
}
