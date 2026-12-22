// Package union implements Plan 9 union directories (bind -a / -b / -c).
//
// As in Plan 9, only the union directory itself is merged: walking a name
// selects the first member that has it, and everything below belongs to
// that member alone. Creates go to the first member marked Create (-c).
//
// One deliberate difference: Plan 9 returns duplicate names when several
// members contain them; Linux tools expect unique getdents entries, so the
// listing keeps only the first (the one a walk would reach).
package union

import (
	"sync"

	"plan9linux/proto"
	"plan9linux/srv9p"
)

type Member struct {
	Dir    srv9p.Dir
	Create bool
}

type Union struct {
	mu      sync.RWMutex
	name    string
	path    uint64
	members []Member
}

func New(name string, members ...Member) *Union {
	return &Union{name: name, path: srv9p.NewPath(), members: members}
}

// Bind adds a member: before=true is bind -b, otherwise bind -a.
func (u *Union) Bind(m Member, before bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if before {
		u.members = append([]Member{m}, u.members...)
	} else {
		u.members = append(u.members, m)
	}
}

func (u *Union) snapshot() []Member {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return append([]Member(nil), u.members...)
}

func (u *Union) Stat() (proto.Dir, error) {
	var d proto.Dir
	if ms := u.snapshot(); len(ms) > 0 {
		if st, err := ms[0].Dir.Stat(); err == nil {
			d = st
		}
	}
	d.Qid = proto.Qid{Type: proto.QTDIR, Path: u.path}
	d.Mode = proto.DMDIR | d.Mode&0777
	if d.Mode&0777 == 0 {
		d.Mode |= 0755
	}
	d.Name, d.Length = u.name, 0
	return d, nil
}

func (u *Union) Walk(name string) (srv9p.Node, error) {
	for _, m := range u.snapshot() {
		if n, err := m.Dir.Walk(name); err == nil {
			return n, nil
		}
	}
	return nil, srv9p.ErrNotFound
}

func (u *Union) List() ([]srv9p.Node, error) {
	seen := map[string]bool{}
	var out []srv9p.Node
	for _, m := range u.snapshot() {
		kids, err := m.Dir.List()
		if err != nil {
			continue
		}
		for _, k := range kids {
			st, err := k.Stat()
			if err != nil || seen[st.Name] {
				continue
			}
			seen[st.Name] = true
			out = append(out, k)
		}
	}
	return out, nil
}

func (u *Union) Create(name string, perm uint32, mode uint8) (srv9p.Node, srv9p.Handle, error) {
	for _, m := range u.snapshot() {
		if !m.Create {
			continue
		}
		if c, ok := m.Dir.(srv9p.Creator); ok {
			return c.Create(name, perm, mode)
		}
	}
	return nil, nil, srv9p.ErrPerm // Plan 9: no -c member means create fails
}
