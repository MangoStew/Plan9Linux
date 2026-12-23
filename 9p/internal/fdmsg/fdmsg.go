// Package fdmsg exchanges one JSON message plus file descriptors over a
// unix socket: the request/response format of p9mountd and p9d's control
// socket.
package fdmsg

import (
	"encoding/json"
	"errors"
	"net"
	"syscall"
)

const maxMsg = 64 * 1024
const maxFds = 16

// Send writes v as JSON with fds attached.
func Send(c *net.UnixConn, v any, fds ...int) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var oob []byte
	if len(fds) > 0 {
		oob = syscall.UnixRights(fds...)
	}
	_, _, err = c.WriteMsgUnix(b, oob, nil)
	return err
}

// Recv reads one message into v and returns the fds that came with it
// (the caller owns and must close them).
func Recv(c *net.UnixConn, v any) ([]int, error) {
	buf, oob := make([]byte, maxMsg), make([]byte, syscall.CmsgSpace(4*maxFds))
	n, oobn, _, _, err := c.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, err
	}
	var fds []int
	if oobn > 0 {
		msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
		if err != nil {
			return nil, err
		}
		for i := range msgs {
			f, err := syscall.ParseUnixRights(&msgs[i])
			if err == nil {
				fds = append(fds, f...)
			}
		}
	}
	if n == 0 {
		Close(fds)
		return nil, errors.New("empty message (peer closed?)")
	}
	if err := json.Unmarshal(buf[:n], v); err != nil {
		Close(fds)
		return nil, err
	}
	return fds, nil
}

func Close(fds []int) {
	for _, fd := range fds {
		syscall.Close(fd)
	}
}

// Dial connects to a unix socket.
func Dial(path string) (*net.UnixConn, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// PeerCred returns the credentials of the process at the other end.
func PeerCred(c *net.UnixConn) (*syscall.Ucred, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var cerr error
	raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	return cred, cerr
}

// Reply is the common response shape.
type Reply struct {
	Err string `json:"err,omitempty"`
	ID  int    `json:"id,omitempty"`
}

// Dup is dup(2), but the programs we start don't get the copy.
func Dup(fd int) (int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	n, err := syscall.Dup(fd)
	if err == nil {
		syscall.CloseOnExec(n)
	}
	return n, err
}
