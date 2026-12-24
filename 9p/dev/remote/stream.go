package remote

// Read-ahead and write-behind for a far TCP connection's data file (its
// server says which files are such: client9p.Fid.Ordered). With one request
// at a time each block waits for the network; here up to maxAhead are on
// their way, as many as it takes: the number doubles while large blocks come,
// and small reads and writes go one by one, as they always did.
//
// What was read ahead is taken from the connection. When the last who has the
// file open closes it, what nobody read is given back, for whoever opens
// it next. A write that went ahead can only fail later, as with a socket: the
// next write says so.

import (
	"context"
	"path"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

const (
	maxAhead   = 8        // blocks of 128 kB
	largeIO    = 32 << 10 // a program that asks for this much wants much
	fullEnough = 16 << 10 // what comes for it then, for more to be asked ahead
	closeWait  = 5 * time.Second
)

// lock is a mutex that can be given up waiting for.
type lock chan struct{}

func (l lock) take(ctx context.Context) error {
	select {
	case l <- struct{}{}:
		return nil
	default:
	}
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (l lock) free() { <-l }

type streamKey struct {
	c    *client9p.Conn
	path string
}

// reader is what is read of a file, shared by all of this tree who have it
// open for reading: what one of them has read ahead is the others' too.
type reader struct {
	f    *client9p.Fid // the first one's; ours to clunk
	refs int           // under tree.mu
	mu   lock
	bmu  sync.Mutex // guards buf, with mu for who takes from it
	buf  []byte
	next []*client9p.Call
	win  int
}

func (r *reader) read(ctx context.Context, p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := r.mu.take(ctx); err != nil {
		return 0, err
	}
	defer r.mu.free()
	if n := r.fromBuf(p); n > 0 {
		return n, nil
	}
	want := len(p)
	if want >= largeIO && r.win > 1 {
		want = r.f.MaxIO()
	}
	if len(r.next) == 0 {
		k, err := r.f.StartRead(want, 0)
		if err != nil {
			return 0, err
		}
		r.next = append(r.next, k)
	}
	a, err := r.next[0].Wait(ctx)
	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err() // it is still on its way, for the next read
	}
	r.next = r.next[1:]
	if err != nil || len(a.Data) == 0 {
		r.win = 1
		return 0, err
	}
	switch {
	case len(p) >= largeIO && len(a.Data) >= fullEnough:
		r.win = min(2*r.win, maxAhead)
		for len(r.next) < r.win-1 {
			k, err := r.f.StartRead(r.f.MaxIO(), 0)
			if err != nil {
				break // the next read finds out
			}
			r.next = append(r.next, k)
		}
	case len(a.Data) < fullEnough/4:
		r.win = max(r.win/2, 1)
	}
	n := copy(p, a.Data)
	if n < len(a.Data) {
		r.bmu.Lock()
		r.buf = append(a.Data[n:len(a.Data):len(a.Data)], r.buf...)
		r.bmu.Unlock()
	}
	return n, nil
}

func (r *reader) fromBuf(p []byte) int {
	r.bmu.Lock()
	defer r.bmu.Unlock()
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n
}

func (r *reader) unread(p []byte) {
	r.bmu.Lock()
	r.buf = append(append([]byte(nil), p...), r.buf...)
	r.bmu.Unlock()
}

// giveBack returns what nobody read. Nobody reads any more.
func (r *reader) giveBack() {
	got := make([]*proto.Fcall, len(r.next))
	var wg sync.WaitGroup
	for i, k := range r.next { // together: each waits for the network
		wg.Go(func() { got[i] = k.Flush() })
	}
	wg.Wait()
	for _, a := range got {
		if a != nil {
			r.buf = append(r.buf, a.Data...)
		}
	}
	r.next = nil
	// the last part first: each goes before what is there
	for size := r.f.MaxIO(); len(r.buf) > 0; {
		i := max(len(r.buf)-size, 0)
		k, err := r.f.StartWrite(r.buf[i:], proto.UnreadOff)
		if err != nil {
			return
		}
		if _, err := k.Wait(context.Background()); err != nil {
			return
		}
		r.buf = r.buf[:i]
	}
}

// writer is what one handle has written.
type writer struct {
	mu   lock
	next []*client9p.Call
	win  int
	err  error
}

// wait waits until at most n writes are on their way.
func (w *writer) wait(ctx context.Context, n int) error {
	for len(w.next) > n {
		a, err := w.next[0].Wait(ctx)
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && int(a.Count) != w.next[0].N {
			err = syscall.EIO
		}
		w.next = w.next[1:]
		if err != nil && w.err == nil {
			w.err = err
		}
	}
	return w.err
}

func (w *writer) write(ctx context.Context, f *client9p.Fid, p []byte) (int, error) {
	if err := w.mu.take(ctx); err != nil {
		return 0, err
	}
	defer w.mu.free()
	if len(p) < largeIO {
		w.win = 1
	}
	if err := w.wait(ctx, w.win-1); err != nil {
		return 0, err
	}
	k, err := f.StartWrite(p, 0)
	if err != nil {
		return 0, err
	}
	if w.win > 1 {
		w.next = append(w.next, k)
		w.win = min(2*w.win, maxAhead)
		return k.N, nil
	}
	a, err := k.Wait(ctx)
	if err != nil && ctx.Err() != nil {
		if a = k.Flush(); a == nil {
			return 0, ctx.Err()
		}
		err = nil
	}
	if err != nil {
		return 0, err
	}
	if len(p) >= largeIO {
		w.win = 2
	}
	return int(a.Count), nil
}

// settle waits until what was written ahead to the connection that name
// belongs to has arrived: a hangup written to its ctl mustn't overtake it.
func (t *tree) settle(ctx context.Context, name string, but *writer) error {
	t.mu.Lock()
	var ws []*writer
	for w, dir := range t.writers {
		if w != but && dir == path.Dir(name) {
			ws = append(ws, w)
		}
	}
	t.mu.Unlock()
	for _, w := range ws {
		if err := w.mu.take(ctx); err != nil {
			return err
		}
		w.wait(ctx, 0) // its error is its own
		w.mu.free()
	}
	return ctx.Err()
}

// stream makes h, just opened, one of an ordered file.
func (h *handle) stream() {
	t := h.n.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := h.mode & 3; m == proto.OREAD || m == proto.ORDWR {
		h.key = streamKey{h.f.Conn(), h.n.path}
		if h.r = t.readers[h.key]; h.r == nil {
			h.r = &reader{f: h.f, mu: make(lock, 1), win: 1}
			if t.readers == nil {
				t.readers = map[streamKey]*reader{}
			}
			t.readers[h.key] = h.r
		}
		h.r.refs++
	}
	if h.mode&3 != proto.OREAD {
		h.w = &writer{mu: make(lock, 1), win: 1}
		if t.writers == nil {
			t.writers = map[*writer]string{}
		}
		t.writers[h.w] = path.Dir(h.n.path)
	}
}

// closeStream is Close for one. What it wrote has to arrive before the
// connection may be hung up, and that can take as long as the far end likes:
// after closeWait it goes on without us.
func (h *handle) closeStream() error {
	done := make(chan error, 1)
	go func() {
		t := h.n.tree
		if h.w != nil {
			h.w.mu.take(context.Background())
			h.w.wait(context.Background(), 0)
			t.mu.Lock()
			delete(t.writers, h.w)
			t.mu.Unlock()
		}
		last := false
		if h.r != nil {
			t.mu.Lock()
			if h.r.refs--; h.r.refs == 0 {
				last = true
				delete(t.readers, h.key)
			}
			t.mu.Unlock()
		}
		var err error
		if last {
			h.r.mu.take(context.Background())
			h.r.giveBack()
			err = h.r.f.Clunk()
		}
		if h.r == nil || h.r.f != h.f {
			err = h.f.Clunk()
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(closeWait):
		return nil
	}
}

// Ordered and Unread: see srv9p.Ordered.
func (h *handle) Ordered() bool   { return h.ordered }
func (h *handle) Unread(p []byte) { h.r.unread(p) }

var _ srv9p.Ordered = (*handle)(nil)

// ---- fids kept ----

// kept is the fid of a walk or stat, for what comes right after it: a program
// that opens a file has the kernel ask for a walk, a stat and an open.
type kept struct{ f *client9p.Fid }

const keepTime = time.Second

func (n *Node) keep(f *client9p.Fid) {
	k := &kept{f}
	if old := n.kept.Swap(k); old != nil {
		old.f.Forget()
	}
	t := n.tree
	t.mu.Lock()
	if t.keeps == nil {
		t.keeps = map[*Node]bool{}
	}
	t.keeps[n] = true
	t.mu.Unlock()
	time.AfterFunc(keepTime, func() {
		if n.kept.CompareAndSwap(k, nil) {
			k.f.Forget()
			t.mu.Lock()
			if n.kept.Load() == nil {
				delete(t.keeps, n)
			}
			t.mu.Unlock()
		}
	})
}

func (n *Node) takeKept() *client9p.Fid {
	k := n.kept.Swap(nil)
	if k == nil {
		return nil
	}
	n.tree.mu.Lock()
	delete(n.tree.keeps, n)
	n.tree.mu.Unlock()
	if k.f.Lost() {
		return nil
	}
	return k.f
}
