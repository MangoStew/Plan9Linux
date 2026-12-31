/* gui/p9wm/wm/xcursor.c, on themes made here in argv[1]. One case a process: the file is read once. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>
#include "../gui/p9wm/wm/p9wm.h"

static char *T;
static int bad;

static void
put32(FILE *f, uint32_t v)
{
	fputc(v, f); fputc(v>>8, f); fputc(v>>16, f); fputc(v>>24, f);
}

static FILE*
make(char *dir, char *name)
{
	char p[1024], *s;
	FILE *f;

	snprintf(p, sizeof p, "%s/%s/%s", T, dir, name);
	for(s = p+strlen(T)+1; (s = strchr(s, '/')) != NULL; *s++ = '/'){
		*s = 0;
		mkdir(p, 0755);
	}
	if((f = fopen(p, "w")) == NULL){ perror(p); exit(1); }
	return f;
}

/* Pictures of 24 and 48, each all of one colour, the hot spot at size/8, size/6. */
static void
theme(char *dir, uint32_t colour)
{
	FILE *f = make(dir, "cursors/left_ptr");
	int i, j, s, pos = 16+2*12;

	fputs("Xcur", f); put32(f, 16); put32(f, 0x10000); put32(f, 2);
	for(i = 1; i <= 2; i++){
		put32(f, 0xFFFD0002); put32(f, 24*i); put32(f, pos);
		pos += 36 + 4*24*i*24*i;
	}
	for(i = 1; i <= 2; i++){
		s = 24*i;
		put32(f, 36); put32(f, 0xFFFD0002); put32(f, s); put32(f, 1);
		put32(f, s); put32(f, s); put32(f, s/8); put32(f, s/6); put32(f, 0);
		for(j = 0; j < s*s; j++)
			put32(f, colour);
	}
	fclose(f);
}

static void
inherits(char *dir, char *from)
{
	FILE *f = make(dir, "index.theme");

	fprintf(f, "[Icon Theme]\nName=x\nInherits=%s\n", from);
	fclose(f);
}

/* In a process of its own: size 0 is no arrow. */
static void
want(char *what, char *name, int times, int size, uint32_t colour)
{
	int w, h, hx, hy, st;
	const uint32_t *p;

	fflush(stdout);
	if(fork() == 0){
		if(name) setenv("XCURSOR_THEME", name, 1); else unsetenv("XCURSOR_THEME");
		p = xcursor_arrow(times, &w, &h, &hx, &hy);
		if(size == 0)
			_exit(p != NULL);
		_exit(p == NULL || w != size || h != size || hx != size/8 || hy != size/6 || p[0] != colour || p[w*h-1] != colour);
	}
	wait(&st);
	if(st != 0){
		printf("%s: wrong (%x)\n", what, st);
		bad = 1;
	}
}

int
main(int, char **argv)
{
	char p[1024], b[20000];
	size_t n, i;
	FILE *f;

	T = argv[1];
	mkdir(T, 0755);
	setenv("HOME", T, 1);
	unsetenv("XDG_DATA_HOME"); unsetenv("XCURSOR_PATH"); unsetenv("XCURSOR_SIZE");
	snprintf(p, sizeof p, "/nowhere:%s/sys", T);
	setenv("XDG_DATA_DIRS", p, 1);
	theme(".icons/mine", 0xFF112233);
	theme("sys/icons/far", 0x80010203);
	inherits(".icons/child", "nothere, far");
	inherits(".icons/ring", "ring2");
	inherits(".icons/ring2", "ring,ring2");
	want("no theme asked for", NULL, 1, 0, 0);
	want("no such theme", "none", 1, 0, 0);
	want("a path is no theme", "../.icons/mine", 1, 0, 0);
	want("~/.icons", "mine", 1, 24, 0xFF112233);
	want("twice as large", "mine", 2, 48, 0xFF112233);
	want("the largest there is", "mine", 4, 48, 0xFF112233);
	want("$XDG_DATA_DIRS", "far", 1, 24, 0x80010203);
	want("Inherits", "child", 1, 24, 0x80010203);
	want("Inherits in a circle", "ring", 1, 0, 0);
	setenv("XCURSOR_SIZE", "48", 1);
	want("$XCURSOR_SIZE", "mine", 1, 48, 0xFF112233);
	unsetenv("XCURSOR_SIZE");
	snprintf(p, sizeof p, "%s/sys/icons", T);
	setenv("XCURSOR_PATH", p, 1);
	want("$XCURSOR_PATH has it", "far", 1, 24, 0x80010203);
	want("$XCURSOR_PATH hasn't", "mine", 1, 0, 0);
	unsetenv("XCURSOR_PATH");

	/* broken files: any answer, but no crash (build with -fsanitize=address) */
	snprintf(p, sizeof p, "%s/.icons/mine/cursors/left_ptr", T);
	f = fopen(p, "r"); n = fread(b, 1, sizeof b, f); fclose(f);
	for(i = 0; i < 400; i++){
		char c[sizeof b];
		size_t len = i < 150 ? i : n;
		int st;

		memcpy(c, b, n);
		if(i >= 150)
			memset(c+4+rand()%72, rand()%3 ? rand() : 0xFF, 1+rand()%4);
		f = make(".icons/broken", "cursors/left_ptr"); fwrite(c, 1, len, f); fclose(f);
		if(fork() == 0){
			int w, h, hx, hy;
			setenv("XCURSOR_THEME", "broken", 1);
			xcursor_arrow(1+i%4, &w, &h, &hx, &hy);
			_exit(0);
		}
		wait(&st);
		if(st != 0){ printf("broken file %zu: %x\n", i, st); bad = 1; }
	}
	return bad;
}
