# The build scripts as targets, for any make (POSIX: GNU make, bmake).
# On Guix, inside ./dev.sh. Choose the compiler with CC in the environment:
#	CC=clang make
# Nothing here is needed: ./build.sh and ./install.sh work without make.

all:
	./build.sh

# p9, p9d and p9mountd: static, no C compiler needed
tools:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./9p/p9 ./9p/p9d ./9p/p9mountd

p9wl:
	mkdir -p bin
	gui/p9wl/build.sh bin/p9wl

p9way:
	mkdir -p bin
	gui/ports/build.sh bin/p9way

p9view:
	mkdir -p bin
	9p/p9view/build.sh bin/p9view

p9auth:
	mkdir -p bin
	gui/session/p9auth/build.sh bin/p9auth

test:
	CGO_ENABLED=0 go test ./...

.PHONY: all tools p9wl p9way p9view p9auth test
