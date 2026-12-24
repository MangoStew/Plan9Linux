package srv9p

import (
	"strconv"
	"strings"
	"syscall"
	"time"

	"plan9linux/9p/proto"
)

// What v9fs does after a short reply to a read of a Stream (see there), and how
// it is told to stop. A read() of N bytes at off that got n < N:
//
//  1. It always asks for the rest: Tread(off+n), of N-n bytes or, if that is
//     more, of a whole message. 0 bytes end this loop.
//  2. If off+n is below the size it thinks the file has, it takes the answer
//     for an accident and sends the same Tread again. 0 bytes end that too.
//
// Then read() returns. A program that wants all N bytes now sends that same
// Tread itself, and must not get a 0: it would be the end of the file. So we
// have to know whether there is a 2. Of a file that we say is empty we can't:
// each write moves the size, a little after we answer it (following that was
// tried: under load, programs saw false ends). So Endless files are said to
// be StreamLen long. Writes don't change that, and there always is a 2.
// See p9_client_read and v9fs_issue_read in Linux 7.3.

// Endless is a Node whose handles are Streams that much may be written to.
type Endless interface{ Endless() bool }

// StreamLen is the length of an Endless file for a Linux kernel, and for our
// own clients, who may serve it to one; for others it is 0, as in Plan 9.
// Programs make room for a file's length, so it isn't larger; a multiple of
// the page size, as wc reads such files; and not a likely length of a real one.
const StreamLen = 1<<30 + 9<<12

// told is what a kernel was told of the length of an Endless file.
type told struct {
	long bool      // StreamLen, and it hasn't cut the file since
	sure bool      // and has acted on it: it opened the file after
	at   time.Time // of our telling
}

// tell corrects the length in a stat for this client, and notes it.
func (c *conn) tell(fd *fid, n Node, d *proto.Dir) {
	if e, ok := n.(Endless); ok && e.Endless() {
		d.Length = StreamLen
	}
	if d.Length != StreamLen {
		return
	}
	if !fd.kernel {
		if !c.verS {
			d.Length = 0
		}
		return
	}
	if !v9fsAgain {
		d.Length = 0
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.told == nil {
		c.told = map[uint64]told{}
	}
	if t := c.told[d.Qid.Path]; !t.long {
		c.told[d.Qid.Path] = told{long: true, at: time.Now()}
	}
}

// opened and cut note what else the kernel does with the file.
func (c *conn) opened(path uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := c.told[path]; t.long {
		t.sure = true
		c.told[path] = t
	}
}

func (c *conn) cut(path uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.told, path)
}

// asksAgain says whether there is a 2 for a read at off. If in doubt, no: then
// a read may end late, but no file ends early.
func (c *conn) asksAgain(path, off uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.told[path]
	return t.long && off < StreamLen && (t.sure || time.Since(t.at) > 100*time.Millisecond)
}

// topUp says whether a Tread is v9fs asking for the rest of a short reply; it
// is to be answered with 0 bytes. The caller holds fd.mu.
func (fd *fid) topUp(f *proto.Fcall, unit uint32) (first, second bool) {
	if fd.again {
		fd.again = false
		if f.Offset == fd.lastOff && f.Count == fd.lastCount {
			return false, true
		}
	}
	rest := fd.lastCount - fd.lastN
	first = fd.lastN > 0 && fd.lastN < fd.lastCount && f.Offset == fd.lastOff+uint64(fd.lastN) &&
		(f.Count == rest || fd.lastCount == unit && f.Count > rest)
	return first, false
}

// v9fsAgain: this Linux does 2, and 0 bytes end it. From 6.12 to 7.3.6 they
// make read() fail instead, so there it is left waiting for more data.
var v9fsAgain = func() bool {
	var u syscall.Utsname
	syscall.Uname(&u)
	var b strings.Builder
	for _, c := range u.Release {
		if c == 0 {
			break
		}
		b.WriteByte(byte(c))
	}
	return kernelAtLeast(b.String(), 7, 3, 7)
}()

func kernelAtLeast(release string, want ...int) bool {
	release, _, _ = strings.Cut(release, "-")
	f := strings.Split(release, ".")
	for i, w := range want {
		n := 0
		if i < len(f) {
			n, _ = strconv.Atoi(f[i])
		}
		if n != w {
			return n > w
		}
	}
	return true
}
