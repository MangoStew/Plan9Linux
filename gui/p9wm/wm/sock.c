/* Unix sockets for draw.c, kept apart from plan9port's headers (which
 * rename listen, accept and friends). */
#define _GNU_SOURCE
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

int
unixlisten(const char *path)
{
	struct sockaddr_un sa;
	int fd;

	memset(&sa, 0, sizeof sa);
	sa.sun_family = AF_UNIX;
	if(strlen(path) >= sizeof sa.sun_path)
		return -1;
	strcpy(sa.sun_path, path);
	unlink(path);
	fd = socket(AF_UNIX, SOCK_STREAM|SOCK_CLOEXEC|SOCK_NONBLOCK, 0);
	if(fd < 0)
		return -1;
	if(bind(fd, (struct sockaddr*)&sa, sizeof sa) < 0 || listen(fd, 16) < 0){
		close(fd);
		return -1;
	}
	chmod(path, 0600);
	return fd;
}

int
unixaccept(int lfd)
{
	return accept4(lfd, NULL, NULL, SOCK_CLOEXEC);
}
