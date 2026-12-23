# The build scripts as targets, for any make (POSIX: GNU make, bmake).
# On Guix, inside ./dev.sh. Choose the compiler with CC in the environment:
#	CC=clang make
# Nothing here is needed: ./build.sh and ./install.sh work without make.

all:
	./build.sh

# p9, p9d and p9mountd: static, no C compiler needed
tools:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/p9 ./cmd/p9d ./cmd/p9mountd

p9wl:
	mkdir -p bin
	p9wl/build.sh bin/p9wl

p9way:
	mkdir -p bin
	contrib/ports/build.sh bin/p9way

p9auth:
	mkdir -p bin
	auth/build.sh bin/p9auth

test:
	CGO_ENABLED=0 go test ./...

.PHONY: all tools p9wl p9way p9auth test
