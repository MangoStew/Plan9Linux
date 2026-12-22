# Plan9Linux — system plan

Status: experimental. Language: Go. Wire protocol and auth: same as 9front.

`README.org` describes the device vision: camera, screen, mic and so on as
9P files. This file plans the core those devices plug into:
- a daemon that serves Plan 9 style kernel devices (`/net`, `/srv`,
  `/proc`, ...) on a normal Linux install,
- per-process namespaces (`rfork n`, `bind`, `mount`),
- import/export between machines, including real 9front machines.

## 1. Interop decision: speak 9front's protocols

Speaking 9front's protocols doesn't conflict with v9fs or plan9port. All
three share the base protocol:

| Piece | Speaks | Consequence |
|---|---|---|
| 9front | 9P2000; auth dp9ik; transport TLS-PSK (rcpu/rimport/rexport, port 17019) | The reference to match |
| Linux v9fs | 9P2000, 9P2000.u, 9P2000.L (choose with `version=9p2000`) | Mounts plain 9P2000 servers fine. Has **no** 9P auth, so it only ever talks to local trusted sockets |
| plan9port | 9P2000 (`9p`, `9pfuse`, `9pserve`, rc, acme) | Works against p9d unchanged. Its factotum (as far as I know, verify) lacks dp9ik, so p9d implements its own |

Decisions:
- **Serve only 9P2000.** Use no `.u` or `.L` extensions. One dialect works
  everywhere. Synthetic files don't need Linux uid numbers, xattrs or locks.
- **Use 9front's file formats exactly**: `/net` ctl messages, `status`
  text, `cs` and `dns` query syntax, and `/proc/N/status` layout. A 9front
  box must be able to `rimport linuxbox /net` and have its own programs
  work.
- **Remote auth = dp9ik + TLS-PSK**, as 9front does. drawterm's C source is
  the reference client implementation to port.
  - Go's `crypto/tls` has no PSK support, so we need a minimal TLS 1.2 PSK
    implementation with the cipher suite 9front uses.
  - This is the biggest interop chunk of work.
- Linux↔Linux links can use the same dp9ik/TLS path. Until that exists,
  9P over SSH/WireGuard (as in README) is the stopgap.

How remote 9P reaches the kernel: v9fs can't authenticate. So **p9d is
always the network endpoint**:
1. p9d dials the remote machine and does dp9ik/TLS.
2. It re-serves the connection on a local unix socket (as plan9port's
   `9pserve` does).
3. Only that local socket gets mounted with v9fs.

A hostile remote server never talks to the kernel 9P client directly. It
only talks to memory-safe Go.

## 2. Components

```
p9d (per user, unprivileged)              p9mountd (root, tiny, audited)
├─ 9P2000 server core                       - creates v9fs mounts on request
├─ devices: net srv proc cons env union     - strict policy, see §3
├─ client: dial/import (dp9ik+TLS)
├─ listener: rcpu/rexport on :17019
└─ exports policy (~/.config/p9/exports)

cmd tools: rfork bind mount unmount ns newns import exportfs srv
```

Go layout:

```
cmd/p9d  cmd/p9mountd  cmd/{rfork,bind,mount,unmount,ns,newns,import}
proto/      9P2000 message codec (own; ~13 message types, needs exact Tflush semantics)
srv9p/      server framework: fid table, blocking reads, flush/cancel
dev/net dev/srv dev/proc dev/cons dev/env dev/union
auth/dp9ik  auth/tlspsk  auth/factotum
```

Use our own 9P codec rather than a library: `hugelgupf/p9` is
9P2000.L-only. `knusbaum/go9p` can serve as a reference. The protocol is
small, and we need full control of blocking reads and `Tflush` for `listen`,
`data` and `notes`.

### Devices (Plan 9 → Linux)

- **`/net`** (`#I`):
  - Files: `tcp/clone`, `tcp/N/{ctl,data,listen,local,remote,status}`,
    plus the same for `udp`.
  - `connect`/`announce` in `ctl` create real sockets. `data` is proxied
    to the socket. `listen` blocks in `accept`.
  - `cs` turns `tcp!host!http` into a clone path plus a ctl string.
  - `dns` uses the system resolver.
  - `ipifc` is backed by netlink.
  - `ether*` uses `AF_PACKET` (privileged, optional).
- **`/srv`** (`#s`): named services. Entries are unix sockets owned by p9d.
  `mount /srv/x /mnt/x` goes through p9mountd.
- **`/proc`** (`#p`, mounted at `/proc` only inside our namespaces):
  - `ctl` maps `kill`/`stop`/`start` to `pidfd_send_signal`.
  - `note` maps notes to signals.
  - `status` and `ns` are translated from Linux procfs and mountinfo.
- **`/dev/cons`, `consctl`**: the controlling tty. `rawon`/`rawoff` map to
  termios.
- **`/env`**: a tree per process group. `rfork`/`newns` sync it with
  `environ` at exec time. That's best effort: Linux keeps the environment
  in process memory.
- **union**: implements `bind -a/-b/-c` (see §3).

## 3. Namespaces and the privileged mount

Goal: `rfork n`, `bind` and `mount` behave like Plan 9 for an
unprivileged user, while the user controls what is shared.

- **`rfork n`** = `unshare(CLONE_NEWUSER | CLONE_NEWNS)`, mapping only the
  user's own uid. This needs no root.
  - It's safe because inside such a user namespace the kernel ignores
    setuid bits of root-owned binaries. So binding over `/etc/passwd`
    can't escalate privileges.
  - Also set `PR_SET_NO_NEW_PRIVS` as a second guard.
  - CAP_SYS_ADMIN is raised as an **ambient** capability, scoped to the
    new user namespace. Otherwise it is lost on exec, and a later `bind`
    command could not mount (spike 0 finding). Verified: same uid inside,
    grandchildren can mount, `sudo` is neutralized.
- **`bind old new`** is a bind mount. Unprivileged users are allowed this
  inside their own user and mount namespace.
- **`bind -a/-b/-c`** (unions): Linux has no union directories, and
  overlayfs is too static. p9d's `union` device serves a merged view of
  its members:
  - lookups follow Plan 9 order,
  - creates go to the `-c` member,
  - the merged view is mounted over the target.
  - Each process stores its union definitions in p9d, so `ns` can print
    them.
- **`mount /srv/x dir`**: v9fs can't be mounted inside a user namespace,
  so **p9mountd** does it. p9mountd is a root daemon run as a Guix
  Shepherd service, deliberately not setuid. The flow:
  1. The tool connects to p9mountd's socket. p9mountd identifies the
     caller with `SO_PEERCRED` and a pidfd.
  2. The tool passes the fd of a 9P connection via `SCM_RIGHTS`.
  3. p9mountd builds the mount with `fsopen("9p")`, `trans=fd`,
     `version=9p2000`, and forced `nosuid,nodev`, then calls `fsmount`.
  4. It returns the detached mount fd, and the caller attaches it with
     `move_mount` in its own namespace.
     - **Decided by spike 0.** The alternative was for the helper to
       `setns` into the caller's namespace. That also worked, but a Go
       thread stuck in the caller's namespace corrupted the helper's own
       namespace checks. **p9mountd never enters a caller's namespace.**
       See `spikes/RESULTS.md`.
- **p9mountd policy** (the security boundary):
  - Accepts only fds whose peer is the calling user's own p9d. It checks
    `SO_PEERCRED` and that the peer's executable is p9d. As a result, the
    kernel 9P client only ever parses p9d's output.
  - Mounts only into mount namespaces whose owning user namespace belongs
    to the caller. It never touches the initial namespace.
  - Logs every mount.
- **Sharing control** lives in `~/.config/p9/exports` and is enforced by
  p9d:
  - The default is to deny everything.
  - Each rule names a tree (for example `/net` or `~/pub`), the read/write
    access, and the remote identity (a dp9ik user or authdom; later a key).
  - Imports always happen because the user asked for one.
  - **Future**: SSH-like keys per remote, rotated automatically every few
    hours. The exports rules already key on identity, so the key format
    can change later without touching the rules.

## 4. Payoffs and demos

1. **Files instead of sockets**: an HTTP GET written in `rc` using
   `/net/tcp/clone`, `ctl` and `data`, exactly as on 9front.
2. **Network import**: `import gateway /net`, and connections leave from
   the gateway.
3. **9front interop**:
   - 9front runs `rimport linuxbox /net` and uses Linux's network.
   - Linux runs `import 9frontbox /` and mounts the 9front file tree.
4. **Unmodified Linux programs**: put `curl` in a network namespace whose
   only interface is a TUN device. Behind it, gVisor `netstack` (Go) dials
   out through whatever `/net/tcp` is mounted in that namespace. Every
   Linux binary then benefits from an imported `/net`.

## 5. Roadmap

0. **Spikes — done 2026-12-17**, all pass (`spikes/RESULTS.md`):
   - The v9fs mount into a user+mount namespace works with a detached
     mount plus `move_mount`, which is the method chosen.
   - Union semantics are correct through v9fs.
   - The 9P2000 codec and server work with both v9fs and plan9port.
1. **Core plus /net — done 2026-12-17** (`spikes/RESULTS.md`, step 1):
   - `/net` tcp, udp, cs and dns are served by `p9d`, which posts them in
     `/srv`.
   - `rfork` builds the namespace root.
   - Demo 1 works: `examples/hget` and `examples/httpd-once`, including a
     real fetch from example.com.
   - Two kernel-mount behaviours are now part of the design:
     - p9d ends v9fs's buffer-filling reads on stream files;
     - errors carry both a Plan 9 text and an errno.
   - Not done yet: `/net/ipifc` and `ether`. They move to step 5.
2. **Namespaces — done 2026-12-17** (`spikes/RESULTS.md`, step 2):
   - `p9 rfork|bind|mount|unmount|ns|newns` work: unions are built from
     directory fds by p9d and are copy-on-write; `newns` reads namespace(6)
     files (`~/.config/p9/namespace`).
   - p9mountd enforces its policy and runs from the Guix package
     (`guix-tools.scm`). In strict mode it trusts only a store-built p9d.
   - Nested `rfork` creates only a new mount namespace, never a new user
     namespace: inherited mounts would otherwise be locked.
   - Not done yet: installing the Shepherd service
     (`etc/p9mountd-service.scm`, needs a system reconfigure and a `p9`
     group), and a Guix Home service to start p9d at login.
3. **Distribution — Linux↔Linux done 2026-12-22** (`spikes/RESULTS.md`,
   step 9); **not tried with a real 9front**:
   - dp9ik (with or without an authentication server), TLS-PSK, `import`,
     the listener on 17019 and the exports policy. Demo 2 works.
   - Decided: the listener takes only the scripts `rimport`, `rcpu` and
     `rexport` send, recognised by `internal/rcscript`. No script from outside
     is ever run: Go does what they would.
   - `rcpu`, `rexport` and reconnecting: done 2026-12-22 (step 16).
   - Not done yet: demo 3 (9front both ways), a key agent (keys are a file of
     mode 600), aan.
4. **TUN/netstack bridge**. Demo 4.
5. **Rest of the system** — done 2026-12-22: `/proc` (posted as
   `/srv/proc`, to be mounted elsewhere than `/proc`, which Linux programs
   need), `/env`, `cpu`. Not done: `/dev/cons` for a tty (a window has its
   own), the plumber, `wait`, `mem` and `ns` in `/proc`.
6. **Devices from README.org** — done 2026-12-22, with pretend sound and
   camera programs in the test; the way back to Linux devices is untried.

## 6. Future directions (not planned yet)

- **Screen and camera as files** between Linux machines, for example
  phone → TV. On the receiving side, imported devices become local devices
  through v4l2loopback and PipeWire (see README.org).
- **Sharing resources**:
  - cores via `cpu` (run with your namespace on a remote machine),
  - storage via exported trees,
  - memory: hard. A Plan 9 model only gets as far as a remote swap or
    ramdisk file server.
- **Rotating keys**, discovery (mDNS listing of `/srv`), and per-device
  consent prompts.
- **Graphics**: p9wm, a GPU-accelerated rio on KMS with an optional
  Wayland bridge (see README.org "Graphics: p9wm").

## 7. Risks and open questions

- **TLS-PSK in Go**: we have to write our own minimal implementation and
  test it against 9front. Security-sensitive code. Written; tested against
  OpenSSL, not 9front, and not reviewed by anyone else.
- **Moving detached mounts across user namespaces**: depends on the
  kernel's rules. Spike 0 settles it.
- **Union semantics through v9fs caching**: may need `cache=none` and
  careful qid and version handling.
- **Performance**: each `data` read or write is a 9P round trip plus a
  copy. That's fine for control and interactive use, and bulk transfer
  loses to native sockets. Use msize ≥ 128K.
- **Mapping 9P uid strings to Linux users** for exported trees: who does
  a remote `glenda` act as locally? For now: as whoever runs p9d.
- **On this Guix machine**: p9mountd needs a Shepherd service in
  `~/.config/guix/config.scm`. Build with Go from `guix shell go`.
