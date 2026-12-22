/* For step10-sdl.sh: prints the events it gets, and paints its window one
 * colour. sdltest surface|gl|render [WIDTH HEIGHT [resizable]] */
#include <SDL3/SDL.h>
#include <SDL3/SDL_opengl.h>
#include <stdio.h>
#include <string.h>

int
main(int argc, char **argv)
{
	int w = 320, h = 200, gl, render, run = 1, n = 0, pw, ph;
	SDL_WindowFlags f = 0;
	SDL_Window *win;
	SDL_Renderer *ren = NULL;
	SDL_GLContext ctx = NULL;
	SDL_Event e;
	SDL_Surface *s;
	Uint64 t0;
	char *c;
	void (APIENTRY *clearcolor)(GLfloat, GLfloat, GLfloat, GLfloat) = NULL;
	void (APIENTRY *clear)(GLbitfield) = NULL;
	void (APIENTRY *viewport)(GLint, GLint, GLsizei, GLsizei) = NULL;
	void (APIENTRY *scissor)(GLint, GLint, GLsizei, GLsizei) = NULL;
	void (APIENTRY *enable)(GLenum) = NULL, (APIENTRY *disable)(GLenum) = NULL;

	setvbuf(stdout, NULL, _IOLBF, 0);
	gl = argc > 1 && strcmp(argv[1], "gl") == 0;
	render = argc > 1 && strcmp(argv[1], "render") == 0;
	if(argc > 3){
		w = SDL_atoi(argv[2]);
		h = SDL_atoi(argv[3]);
	}
	if(argc > 4)
		f |= SDL_WINDOW_RESIZABLE;
	if(gl)
		f |= SDL_WINDOW_OPENGL;
	if(!SDL_Init(SDL_INIT_VIDEO) || (win = SDL_CreateWindow("sdltest", w, h, f)) == NULL){
		printf("error %s\n", SDL_GetError());
		return 1;
	}
	printf("driver %s\n", SDL_GetCurrentVideoDriver());
	if(gl){
		ctx = SDL_GL_CreateContext(win);
		if(ctx == NULL){
			printf("error %s\n", SDL_GetError());
			return 1;
		}
		clearcolor = (void*)SDL_GL_GetProcAddress("glClearColor");
		clear = (void*)SDL_GL_GetProcAddress("glClear");
		viewport = (void*)SDL_GL_GetProcAddress("glViewport");
		scissor = (void*)SDL_GL_GetProcAddress("glScissor");
		enable = (void*)SDL_GL_GetProcAddress("glEnable");
		disable = (void*)SDL_GL_GetProcAddress("glDisable");
		SDL_GL_SetSwapInterval(1);
		printf("gl %s\n", (char*)((const GLubyte *(APIENTRY*)(GLenum))SDL_GL_GetProcAddress("glGetString"))(GL_RENDERER));
	}else if(render){
		ren = SDL_CreateRenderer(win, NULL);
		printf("renderer %s\n", ren ? SDL_GetRendererName(ren) : SDL_GetError());
		SDL_SetRenderVSync(ren, 1);
	}else{
		SDL_GetWindowSurface(win);
		SDL_SetWindowSurfaceVSync(win, 1);
	}
	SDL_StartTextInput(win);
	SDL_GetWindowSize(win, &pw, &ph);
	printf("size %d %d\n", pw, ph);
	t0 = SDL_GetTicks();
	while(run){
		while(SDL_PollEvent(&e))
			switch(e.type){
			case SDL_EVENT_QUIT:
				printf("quit\n");
				run = 0;
				break;
			case SDL_EVENT_WINDOW_RESIZED:
				printf("size %d %d\n", e.window.data1, e.window.data2);
				break;
			case SDL_EVENT_KEY_DOWN:
			case SDL_EVENT_KEY_UP:
				printf("%s %s%s\n", e.key.down ? "down" : "up", SDL_GetKeyName(e.key.key), e.key.repeat ? " repeat" : "");
				if(!e.key.down)
					break;
				if(e.key.key == SDLK_F1)
					printf("fullscreen %d\n", SDL_SetWindowFullscreen(win, !(SDL_GetWindowFlags(win) & SDL_WINDOW_FULLSCREEN)));
				if(e.key.key == SDLK_F2)
					printf("relative %d\n", SDL_SetWindowRelativeMouseMode(win, !SDL_GetWindowRelativeMouseMode(win)));
				if(e.key.key == SDLK_F3){
					c = SDL_GetClipboardText();
					printf("clipboard %s\n", c);
					SDL_free(c);
					SDL_SetClipboardText("from SDL");
				}
				if(e.key.key == SDLK_F4)
					SDL_SetWindowSize(win, 400, 300);
				if(e.key.key == SDLK_F5){
					t0 = SDL_GetTicks();
					n = 0;
				}
				if(e.key.key == SDLK_F6)
					printf("fps %.0f\n", n*1000.0/(SDL_GetTicks()-t0+1));
				if(e.key.key == SDLK_F7){	/* all of video, again */
					SDL_WarpMouseInWindow(win, 11, 12);
				}
				break;
			case SDL_EVENT_TEXT_INPUT:
				printf("text %s\n", e.text.text);
				break;
			case SDL_EVENT_MOUSE_MOTION:
				printf("motion %g %g by %g %g\n", e.motion.x, e.motion.y, e.motion.xrel, e.motion.yrel);
				break;
			case SDL_EVENT_MOUSE_BUTTON_DOWN:
			case SDL_EVENT_MOUSE_BUTTON_UP:
				printf("button %d %s\n", e.button.button, e.button.down ? "down" : "up");
				break;
			case SDL_EVENT_MOUSE_WHEEL:
				printf("wheel %g\n", e.wheel.y);
				break;
			}
		if(gl){		/* the lower half another colour: it must not be upside down */
			SDL_GetWindowSizeInPixels(win, &pw, &ph);
			viewport(0, 0, pw, ph);
			disable(GL_SCISSOR_TEST);
			clearcolor(0x33/255., 0x22/255., 0x11/255., 1);
			clear(GL_COLOR_BUFFER_BIT);
			enable(GL_SCISSOR_TEST);
			scissor(0, 0, pw, ph/2);
			clearcolor(0x66/255., 0x55/255., 0x44/255., 1);
			clear(GL_COLOR_BUFFER_BIT);
			SDL_GL_SwapWindow(win);
		}else if(render){
			SDL_SetRenderDrawColor(ren, 0x33, 0x22, 0x11, 255);
			SDL_RenderClear(ren);
			SDL_RenderPresent(ren);
		}else if((s = SDL_GetWindowSurface(win)) != NULL){
			SDL_FillSurfaceRect(s, NULL, SDL_MapSurfaceRGB(s, 0x33, 0x22, 0x11));
			SDL_UpdateWindowSurface(win);
		}
		n++;
		if(!gl && !render && n > 20)
			SDL_WaitEventTimeout(NULL, 50);
	}
	SDL_Quit();
	printf("done\n");
	return 0;
}
