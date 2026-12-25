/*
 * p9view: run a program with a window's files on /wm, and leave it all that
 * a login has, sudo too. Setuid root, so all it does is this:
 *
 *	p9view FD PROGRAM [ARG ...]
 *
 * FD is a 9P connection to the user's p9d; $wmpass is the attach name. It
 *	- makes a mount namespace (no user namespace: that is what ends sudo),
 *	- as the user, has p9mountd make a mount of FD: nosuid, nodev,
 *	- puts that on /wm, and nothing anywhere else,
 *	- becomes the user again, for good, and runs PROGRAM.
 *
 * What the user can choose is FD, the attach name and PROGRAM, never a path
 * to mount on: with that they could cover /etc/sudoers. Nor is the user able
 * to mount in the namespace; for that there is p9 rfork, where setuid
 * programs don't work.
 *
 * PROGRAM is run whatever happens, as the user. Its environment is P9VIEW
 * alone: "ok", or what went wrong. p9 view (9p/p9/view.go) is the PROGRAM
 * meant; it restores the environment, or falls back on p9 rfork.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <sched.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mount.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/statvfs.h>
#include <sys/syscall.h>
#include <sys/time.h>
#include <sys/un.h>
#include <sys/vfs.h>
#include <unistd.h>

#define SOCK	"/run/p9mountd.sock"	/* not from the environment */
#define WM	"/wm"

enum {
	Movemount	= 429,	/* the system call; the same on every machine */
	Fempty		= 0x04,
	Tempty		= 0x40,
	Setgroup	= 0x100,
	V9fs		= 0x01021997,
};

static uid_t uid;
static gid_t gid;
static char result[600] = "P9VIEW=";

static int
fail(const char *fmt, ...)
{
	va_list a;
	int e = errno;
	size_t n;

	va_start(a, fmt);
	vsnprintf(result + 7, sizeof result - 7, fmt, a);
	va_end(a);
	n = strlen(result);
	if(e != 0)
		snprintf(result + n, sizeof result - n, ": %s", strerror(e));
	return -1;
}

/* A user's process could leave 0, 1 or 2 closed, for a file of ours to be it. */
static void
stdfds(void)
{
	int fd;

	do
		if((fd = open("/dev/null", O_RDWR)) < 0)
			_exit(126);
	while(fd <= 2);
	close(fd);
}

/* The mount point: a directory that only root can change. */
static int
wmdir(void)
{
	struct stat st;
	mode_t m;

	m = umask(022);
	if(mkdir(WM, 0755) == 0 && lchown(WM, 0, 0) < 0){
		umask(m);
		return fail("chown " WM);
	}
	umask(m);
	errno = 0;
	if(lstat(WM, &st) < 0)
		return fail(WM);
	if(!S_ISDIR(st.st_mode) || st.st_uid != 0 || (st.st_mode & 022) != 0)
		return fail(WM " is not a directory that only root can write");
	return 0;
}

/* p9mountd makes the mount: it has the rules for what may be mounted. */
static int
getmount(int p9, const char *spec)
{
	struct sockaddr_un sa = { .sun_family = AF_UNIX, .sun_path = SOCK };
	struct timeval tv = { .tv_sec = 10 };
	struct ucred cred;
	socklen_t len = sizeof cred;
	struct statfs fs;
	char msg[256], ctl[CMSG_SPACE(sizeof(int))];
	struct iovec v = { msg, 0 };
	struct msghdr h = { .msg_iov = &v, .msg_iovlen = 1 };
	struct cmsghdr *c;
	ssize_t n;
	int s, fd = -1;

	if((s = socket(AF_UNIX, SOCK_STREAM|SOCK_CLOEXEC, 0)) < 0)
		return fail("socket");
	setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
	setsockopt(s, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof tv);
	if(connect(s, (struct sockaddr*)&sa, sizeof sa) < 0)
		return fail(SOCK);
	if(getsockopt(s, SOL_SOCKET, SO_PEERCRED, &cred, &len) < 0 || cred.uid != 0){
		errno = 0;
		return fail(SOCK " is not root's");
	}
	v.iov_len = snprintf(msg, sizeof msg, "{\"label\":\"p9!" WM "\",\"spec\":\"%s\"}", spec);
	memset(ctl, 0, sizeof ctl);
	h.msg_control = ctl;
	h.msg_controllen = sizeof ctl;
	c = CMSG_FIRSTHDR(&h);
	c->cmsg_level = SOL_SOCKET;
	c->cmsg_type = SCM_RIGHTS;
	c->cmsg_len = CMSG_LEN(sizeof(int));
	memcpy(CMSG_DATA(c), &p9, sizeof(int));
	if(sendmsg(s, &h, MSG_NOSIGNAL) != (ssize_t)v.iov_len)
		return fail("to p9mountd");

	v.iov_len = sizeof msg - 1;
	memset(ctl, 0, sizeof ctl);
	h.msg_controllen = sizeof ctl;
	if((n = recvmsg(s, &h, MSG_CMSG_CLOEXEC)) <= 0)
		return fail("from p9mountd");
	msg[n] = 0;
	close(s);
	errno = 0;
	if((c = CMSG_FIRSTHDR(&h)) == NULL || c->cmsg_level != SOL_SOCKET
	|| c->cmsg_type != SCM_RIGHTS || c->cmsg_len != CMSG_LEN(sizeof(int)))
		return fail("p9mountd: %s", msg);
	memcpy(&fd, CMSG_DATA(c), sizeof(int));
	if(fstatfs(fd, &fs) < 0)
		return fail("statfs");
	if(fs.f_type != V9fs || (fs.f_flags & (ST_NOSUID|ST_NODEV)) != (ST_NOSUID|ST_NODEV))
		return fail("p9mountd sent another kind of mount");
	return fd;
}

static int
view(int p9, const char *spec)
{
	int old, new, m;

	if((old = open("/", O_PATH|O_CLOEXEC)) < 0)
		return fail("/");
	if(unshare(CLONE_NEWNS) < 0)
		return fail("unshare");
	/* Mounts are shared with the host, or a disk that is mounted in a
	 * window (sudo mount) would be there alone. But not /wm, so / is private
	 * while we mount there. */
	if(mount(NULL, "/", NULL, MS_PRIVATE, NULL) < 0)
		return fail("make / private");
	if(mount(NULL, WM, NULL, MS_PRIVATE, NULL) == 0)	/* that of the window we are started in */
		while(umount2(WM, MNT_DETACH|UMOUNT_NOFOLLOW) == 0)
			;
	if(wmdir() < 0)	/* now, for what is under those */
		return -1;
	/* A mount of its own under it, never shared: or umount /wm, by root in a
	 * window, would unmount every window's. */
	if(mount(WM, WM, NULL, MS_BIND, NULL) < 0 || mount(NULL, WM, NULL, MS_PRIVATE, NULL) < 0)
		return fail("bind " WM);

	if(setegid(gid) < 0 || seteuid(uid) < 0)
		return fail("seteuid");
	m = getmount(p9, spec);
	if(seteuid(0) < 0)
		return fail("seteuid 0");
	if(m < 0)
		return -1;
	if(syscall(Movemount, m, "", AT_FDCWD, WM, Fempty) < 0)
		return fail("move_mount");
	close(m);

	/* / as it was: shared with the host's again, if it was shared. An error
	 * means it wasn't, or Linux < 5.15. */
	if((new = open("/", O_PATH|O_CLOEXEC)) >= 0){
		syscall(Movemount, old, "", new, "", Fempty|Tempty|Setgroup);
		close(new);
	}
	close(old);
	return 0;
}

/* For good: all three ids. If that fails nothing may run. */
static void
drop(void)
{
	uid_t r, e, s;
	gid_t gr, ge, gs;

	if(setresgid(gid, gid, gid) < 0 || setresuid(uid, uid, uid) < 0
	|| getresuid(&r, &e, &s) < 0 || r != uid || e != uid || s != uid
	|| getresgid(&gr, &ge, &gs) < 0 || gr != gid || ge != gid || gs != gid
	|| uid != 0 && (setuid(0) == 0 || seteuid(0) == 0))
		_exit(126);
}

int
main(int argc, char **argv)
{
	char *env[] = { result, NULL };
	const char *spec, *p;
	char *end;
	long fd;

	stdfds();
	uid = getuid();
	gid = getgid();
	if(argc == 2 && (strcmp(argv[1], "-h") == 0 || strcmp(argv[1], "--help") == 0)){
		drop();
		printf("usage: p9view fd /program [arg ...]\n\n"
			"Run program with a window's files on /wm; sudo works there. p9 view starts\n"
			"it, with fd connected to p9d. It has to be installed setuid root.\n");
		return 0;
	}
	if(argc < 3 || argv[2][0] != '/'){
		fprintf(stderr, "usage: p9view fd /program [arg ...]\n");
		return 2;
	}
	fd = strtol(argv[1], &end, 10);
	spec = getenv("wmpass");
	if(spec == NULL)
		spec = "";
	for(p = spec; *p >= 'a' && *p <= 'z' || *p >= 'A' && *p <= 'Z' || *p >= '0' && *p <= '9' || *p == '-'; p++)
		;
	errno = 0;
	if(*end != 0 || end == argv[1] || fd < 3 || fd > 1<<20)
		fail("bad fd");
	else if(*p != 0 || p - spec > 128)
		fail("bad attach name");
	else if(uid == 0)
		fail("root has no use for this");
	else if(geteuid() != 0)
		fail("not setuid root here");
	else if(view(fd, spec) == 0)
		strcpy(result, "P9VIEW=ok");
	drop();
	if(fd >= 3 && fd <= 1<<20)
		close(fd);
	execve(argv[2], argv + 2, env);
	fprintf(stderr, "p9view: %s: %s\n", argv[2], strerror(errno));
	return 127;
}
