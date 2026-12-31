/* For step13-ports.sh: p9win's sockets, and p9wm's side of them with a program
 * that is rude or slow. It says what it saw on standard output. */
#include "../gui/ports/p9win.c"

static P9win *w;

/* events until one of type, 3 s at most */
static int
until(int type, P9event *e)
{
	struct pollfd p;
	long end;

	for(end = msec() + 4000; msec() < end;){
		while(p9win_event(w, e))
			if(e->type == type)
				return 1;
		p.fd = p9win_fd(w);
		p.events = POLLIN;
		poll(&p, 1, 100);
	}
	return 0;
}

static void
say(const char *s)
{
	puts(s);
	fflush(stdout);
}

int
main(int argc, char **argv)
{
	static const char *const bad[] = { "", "show", "show 9", "show x", "show 1 2 3 4 5 6", "buf 1 1 4",
		"dmabuf 0 10 10 1 1 1 0 40", "dmabuf 0 10 10 1 1 9 0 40", "drop it", "\xff\xfe", "cursor zz", "warp", "alpha", "label " };
	P9event e;
	P9win *v;
	char big[1000];
	int p[2], x, y, st, i, fd[4];
	uint32_t *pix;

	signal(SIGHUP, SIG_IGN);	/* p9wm sends it with a deleted window */
	if((w = p9win_open(0)) == NULL)
		return 1;
	if(argc > 1 && strcmp(argv[1], "2") == 0){	/* the second program in one window */
		say("opened");
		return 0;
	}
	if(w->sock < 0 || p9win_size(w, &x, &y) < 0)
		return 2;
	say("sockets");
	if((pix = p9win_pixels(w, x, y, &st)) == NULL || w->remote || p9win_show(w, 0, 0, x, y) < 0 || p9win_vsync(w) < 0)
		return 3;
	say("shown");
	if(!since(w->shown, w->show))
		say("vsync timed out");
	/* what isn't there */
	if(p9win_showbuf(w, 2) == 0 && p9win_vsync(w) == 0 && p9win_showbuf(w, 2) < 0)
		say("no slot: said at the next show");
	if(pipe(p) < 0)
		return 4;
	if(picture(w, "buf 10 10 40", 12, p, 1) == 0 && await(w) < 0)
		say("not a memfd: refused");
	for(i = 0; i < 4; i++)
		fd[i] = p[0];
	for(i = 0; i < (int)(sizeof bad/sizeof bad[0]); i++)
		if(bad[i][0]){
			picture(w, bad[i], strlen(bad[i]), fd, i%5);
			tell(w->sock, bad[i], strlen(bad[i]), fd, i%5);
		}
	memset(big, 'x', sizeof big);
	picture(w, big, sizeof big, NULL, 0);
	if(await(w) < 0 && p9win_show(w, 0, 0, 1, 1) == 0)
		say("nonsense: refused, and it goes on");
	snprintf(big, sizeof big, "%s 2", argv[0]);
	if(system(big) != 0)
		say("a second program: in use");
	/* paced */
	if(p9win_pace(w) == 0 && p9win_show(w, 0, 0, x, y) == 0 && until(P9frame, &e))
		say("paced: a frame");
	if(p9win_showbuf(w, 3) == 0 && until(P9lost, &e))
		say("paced: lost");
	/* another, closed at once; and one that closes a socket only */
	for(i = 0; i < 20; i++){
		if((v = p9win_open(1)) == NULL)
			return 5;
		if(i%2)
			shutdown(v->pics, SHUT_RDWR);
		p9win_close(v);
	}
	say("opened and closed 20");
	/* the test moves the pointer, types and resizes meanwhile */
	say("asleep");
	while(argc > 1 && access(argv[1], F_OK) < 0)	/* until the test is done with that */
		usleep(50000);
	i = 0;
	while(p9win_event(w, &e)){
		if(e.type == P9mouse){
			x = e.x;
			y = e.y;
			i++;
		}
	}
	printf("%s\n", i < 390 ? "it was full" : "it never was full");
	printf("last at %d %d; %s\n", x, y, w->kbd.nold ? "a key is down" : "no key is down");
	p9win_size(w, &x, &y);
	printf("size %d %d\n", x, y);
	/* closed and opened again: the same one */
	p9win_close(w);
	if(p9win_open(0) == w && p9win_size(w, &x, &y) == 0 && p9win_pixels(w, x, y, &st) && p9win_show(w, 0, 0, x, y) == 0)
		say("opened again");
	if(until(P9gone, &e))
		say("gone");
	return 0;
}
