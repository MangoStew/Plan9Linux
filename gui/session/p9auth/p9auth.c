/*
 * p9auth: is this your password? It reads a line, and asks PAM about the
 * user who runs it. Exit status: 0 yes, 1 no, 2 it can't tell (and why, on
 * stderr). p9wm runs it to unlock the screen (gui/p9wm/lock.go); by hand,
 * it shows whether that would work.
 *
 * The PAM service is p9wm if /etc/pam.d has it, else login. Neither needs
 * this program to be setuid: pam_unix has a helper for one's own password.
 */
#define _GNU_SOURCE
#include <pwd.h>
#include <security/pam_appl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <termios.h>
#include <unistd.h>

#ifndef CONFDIR
#define CONFDIR NULL	/* the system's; a test has its own */
#endif

static char pw[1024];

static int
conv(int n, const struct pam_message **m, struct pam_response **out, void *arg)
{
	struct pam_response *r;
	int i;

	(void)arg;
	if(n <= 0 || n > PAM_MAX_NUM_MSG || (r = calloc(n, sizeof *r)) == NULL)
		return PAM_CONV_ERR;
	for(i = 0; i < n; i++)
		if(m[i]->msg_style == PAM_PROMPT_ECHO_OFF && (r[i].resp = strdup(pw)) == NULL
		|| m[i]->msg_style == PAM_PROMPT_ECHO_ON){	/* not a password */
			while(i-- > 0)
				free(r[i].resp);
			free(r);
			return PAM_CONV_ERR;
		}
	*out = r;
	return PAM_SUCCESS;
}

int
main(int argc, char **argv)
{
	struct pam_conv c = { conv, NULL };
	pam_handle_t *h;
	struct passwd *u;
	struct termios t, quiet;
	const char *service;
	ssize_t k;
	size_t n;
	int r, tty;

	if(argc > 1){
		int help = strcmp(argv[1], "-h") == 0 || strcmp(argv[1], "--help") == 0;
		fprintf(help ? stdout : stderr, "usage: p9auth\n\n"
			"Read a line, and ask PAM if it is your password. p9wm unlocks the screen with\n"
			"it. Exit status: 0 yes, 1 no, 2 it can't tell.\n");
		return help ? 0 : 2;
	}
	tty = tcgetattr(0, &t) == 0;
	if(tty){
		quiet = t;
		quiet.c_lflag &= ~ECHO;
		tcsetattr(0, TCSAFLUSH, &quiet);
		fprintf(stderr, "Password: ");
	}
	for(n = 0; n < sizeof pw - 1; n += k)
		if((k = read(0, pw + n, 1)) <= 0 || pw[n] == '\n')
			break;
	pw[n] = 0;
	if(tty){
		tcsetattr(0, TCSAFLUSH, &t);
		fprintf(stderr, "\n");
	}
	u = getpwuid(getuid());
	if(u == NULL){
		fprintf(stderr, "p9auth: no user %d\n", (int)getuid());
		return 2;
	}
	service = CONFDIR || access("/etc/pam.d/p9wm", F_OK) == 0 ? "p9wm" : "login";
	r = pam_start_confdir(service, u->pw_name, &c, CONFDIR, &h);
	if(r != PAM_SUCCESS){
		fprintf(stderr, "p9auth: pam: %s\n", pam_strerror(NULL, r));
		return 2;
	}
	r = pam_authenticate(h, 0);
	explicit_bzero(pw, sizeof pw);
	if(r != PAM_SUCCESS)
		fprintf(stderr, "p9auth: %s: %s\n", service, pam_strerror(h, r));
	pam_end(h, r);
	if(r == PAM_SUCCESS)
		return 0;
	return r == PAM_AUTH_ERR || r == PAM_MAXTRIES ? 1 : 2;
}
