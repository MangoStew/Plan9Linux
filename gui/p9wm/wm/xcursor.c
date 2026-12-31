/*
 * The desktop's arrow from an Xcursor theme, so that it is the one Wayland and
 * X programs have. Plain C. Only what an arrow needs: one picture, no
 * animation. The files are Xcursor(3)'s: a table of pictures of several sizes,
 * numbers little-endian.
 */
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include "p9wm.h"

enum {
	Maxsize = 64,		/* what the hardware's cursor holds */
	Maxfile = 8<<20,
	Maxthemes = 16,		/* looked at: they may inherit in a circle */
};

static uint32_t
le(const unsigned char *p)
{
	return p[0] | p[1]<<8 | p[2]<<16 | (uint32_t)p[3]<<24;
}

/* All of a plain file, with a 0 after it; NULL if there is none. */
static unsigned char*
slurp(const char *path, size_t *n)
{
	struct stat st;
	unsigned char *b;
	FILE *f;

	if(stat(path, &st) < 0 || !S_ISREG(st.st_mode) || st.st_size > Maxfile || (f = fopen(path, "re")) == NULL)
		return NULL;
	if((b = malloc(st.st_size+1)) != NULL){
		*n = fread(b, 1, st.st_size, f);
		b[*n] = 0;
	}
	fclose(f);
	return b;
}

/* Where themes are, as libXcursor has it, and what $XDG_DATA_DIRS says (Guix, Nix, Flatpak). */
static void
themedirs(char *buf, int n)
{
	const char *s, *home;
	char *dirs, *d, *save;
	int l;

	if((s = getenv("XCURSOR_PATH")) != NULL && *s){
		snprintf(buf, n, "%s", s);
		return;
	}
	if((home = getenv("HOME")) == NULL)
		home = "";
	if((s = getenv("XDG_DATA_HOME")) != NULL && *s)
		l = snprintf(buf, n, "%s/icons:%s/.icons", s, home);
	else
		l = snprintf(buf, n, "%s/.local/share/icons:%s/.icons", home, home);
	s = getenv("XDG_DATA_DIRS");
	if((dirs = strdup(s ? s : "")) == NULL)
		return;
	for(d = strtok_r(dirs, ":", &save); d && l < n; d = strtok_r(NULL, ":", &save))
		l += snprintf(buf+l, n-l, ":%s/icons", d);
	if(l < n)
		snprintf(buf+l, n-l, ":/usr/local/share/icons:/usr/share/icons");
	free(dirs);
}

/* The arrow's file in this theme, or in those it inherits from. */
static unsigned char*
find(const char *dirs, const char *theme, size_t *n, int *left)
{
	static const char *files[] = { "cursors/left_ptr", "cursors/default", "index.theme" };
	char path[1024], *s, *t, *save, *parents;
	const char *d;
	unsigned char *b;
	int i, l;

	if(--*left < 0 || theme[0] == '.' || strchr(theme, '/') != NULL)
		return NULL;
	parents = NULL;
	for(d = dirs; *d; d += l + (d[l] == ':')){
		l = strcspn(d, ":");
		for(i = 0; i < 3; i++){
			if(i == 2 && parents != NULL)
				continue;
			if(snprintf(path, sizeof path, "%.*s/%s/%s", l, d, theme, files[i]) >= (int)sizeof path)
				continue;
			if((b = slurp(path, n)) == NULL)
				continue;
			if(i < 2 && *n >= 16 && memcmp(b, "Xcur", 4) == 0){
				free(parents);
				return b;
			}
			if(i == 2 && (s = strstr((char*)b, "\nInherits")) != NULL){
				s += strlen("\nInherits");
				s += strspn(s, " \t");
				if(*s == '=')
					parents = strndup(s+1, strcspn(s+1, "\r\n"));
			}
			free(b);
		}
	}
	b = NULL;
	for(t = parents ? strtok_r(parents, ",;: \t", &save) : NULL; t && b == NULL; t = strtok_r(NULL, ",;: \t", &save))
		b = find(dirs, t, n, left);
	free(parents);
	return b;
}

/*
 * The arrow of $XCURSOR_THEME, for an output that shows things times as large:
 * the picture nearest to $XCURSOR_SIZE (24) times that. NULL: no such theme, or
 * none asked for. The file is read once; the pixels are good until the next call.
 */
const uint32_t*
xcursor_arrow(int times, int *w, int *h, int *hx, int *hy)
{
	static uint32_t pix[Maxsize*Maxsize];
	static unsigned char *file;
	static size_t n;
	static int tried;
	unsigned char *p;
	char dirs[4096], *s;
	uint32_t i, ntoc, head, pos, best, pw, ph;
	int want, d, bestd, left;

	if(!tried){
		tried = 1;
		if((s = getenv("XCURSOR_THEME")) != NULL && *s){
			themedirs(dirs, sizeof dirs);
			left = Maxthemes;
			file = find(dirs, s, &n, &left);
		}
	}
	if(file == NULL)
		return NULL;
	want = (s = getenv("XCURSOR_SIZE")) != NULL ? atoi(s) : 0;
	if(want <= 0 || want > 1024)
		want = 24;
	want *= times;

	best = 0;
	bestd = 0;
	head = le(file+4);
	ntoc = le(file+12);
	if(head > n)
		return NULL;
	for(i = 0; i < ntoc && (n-head)/12 > i; i++){
		p = file + head + 12*(size_t)i;	/* type, size, where */
		pos = le(p+8);
		if(le(p) != 0xFFFD0002 || pos == 0 || pos > n || n-pos < 36)
			continue;
		p = file + pos;		/* head, type, size, version, w, h, hot x, hot y, delay */
		pw = le(p+16);
		ph = le(p+20);
		if(pw == 0 || ph == 0 || pw > Maxsize || ph > Maxsize || (n-pos-36)/4 < pw*ph
		|| le(p+24) >= pw || le(p+28) >= ph)
			continue;
		d = abs((int)(le(p+8)&0xFFFF) - want);
		if(best == 0 || d < bestd){
			best = pos;
			bestd = d;
		}
	}
	if(best == 0)
		return NULL;
	p = file + best;
	*w = le(p+16);
	*h = le(p+20);
	*hx = le(p+24);
	*hy = le(p+28);
	for(i = 0; i < (uint32_t)(*w * *h); i++)
		pix[i] = le(p+36+4*i);
	return pix;
}
