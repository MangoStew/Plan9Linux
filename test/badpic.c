/* Preloaded into p9wm -b win by step13-ports.sh win. The kind of each picture
 * that is written to a "window" file goes to $T/kinds; while $T/bad is there
 * writing them fails, and if it is $T/badonce, once. */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static int
bad(const char *path, int flags)
{
	char b[512];
	size_t n = strlen(path);

	if(n < 7 || strcmp(path+n-7, "/window") != 0 || (flags & O_ACCMODE) == O_RDONLY)
		return 0;
	errno = EIO;
	snprintf(b, sizeof b, "%s/badonce", getenv("T"));
	if(unlink(b) == 0)
		return 1;
	snprintf(b, sizeof b, "%s/bad", getenv("T"));
	return access(b, F_OK) == 0 ? (errno = EIO, 1) : 0;
}

#define OPEN(name) \
int name(const char *path, int flags, ...) \
{ \
	static int (*real)(const char*, int, ...); \
	va_list a; \
	int mode; \
	va_start(a, flags); mode = va_arg(a, int); va_end(a); \
	if(!real) real = dlsym(RTLD_NEXT, #name); \
	return bad(path, flags) ? -1 : real(path, flags, mode); \
}
OPEN(open)
OPEN(open64)

ssize_t
write(int fd, const void *p, size_t n)
{
	static ssize_t (*real)(int, const void*, size_t);
	char b[512];
	FILE *f;

	if(!real) real = dlsym(RTLD_NEXT, "write");
	if(n > 61 && ((char*)p)[59] == ' ' && ((char*)p)[11] == ' '){
		snprintf(b, sizeof b, "%s/kinds", getenv("T"));
		if((f = fopen(b, "a")) != NULL){
			fprintf(f, "%.11s\n", (const char*)p);
			fclose(f);
		}
	}
	return real(fd, p, n);
}
