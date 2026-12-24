#!/bin/sh
# A wall of coloured lights, each row a p9ui :bar of its own.
#	ledwall [COLUMNS [ROWS]]	48 by 24 if not said
# Life, plasma, fire or rain: click a name. A click on a light puts one there
# (life: a glider with button 3); the wheel over the wall changes the speed.
# LAYER=bottom has it under the windows.
cols=${1:-48} rows=${2:-24}
case $cols$rows in *[!0-9]*) echo "usage: ledwall [COLUMNS [ROWS]]" >&2; exit 2;; esac

# Clicks and ticks come by one pipe, which has no name once it is open.
pipe=$(mktemp -u) && mkfifo -m 600 "$pipe" && exec 3<>"$pipe" && rm "$pipe" || exit 1

awk -v cols="$cols" -v rows="$rows" -v layer="${LAYER:-top}" '
function rgb(r, g, b) { return sprintf("%02x%02x%02x", r, g, b) }
# ramp makes 32 colours, from l: "r g b  r g b ...", as pal[name, 0..31]
function ramp(name, l,	v, n, i, f, k) {
	n = split(l, v, " ") / 3 - 1
	for (i = 0; i < 32; i++) {
		f = i * n / 31; k = int(f); if (k >= n) k = n - 1; f -= k; k *= 3
		pal[name, i] = rgb(v[k+1] + (v[k+4]-v[k+1])*f, v[k+2] + (v[k+5]-v[k+2])*f, v[k+3] + (v[k+6]-v[k+3])*f)
	}
}
function row(y) {
	return sprintf("p9ui :bar -layer %s -anchor top -reserve 0 -size %dx14 -margin %d,0,0,0 -pad 8 -font monospace -fontsize 6.65 -bg 0b0c12f0 >&3",
		layer, cols * 14 + 12, top + 30 + y * 14)
}
function button(name, on) {
	return "%{A:" name "}%{P#" (on ? "e0913a" : "ffffff18") "}%{F#" (on ? "14110c" : "c9c4b8") "}" name "%{F-}%{P-}%{A} "
}
function head(	l) {
	l = "%{l}" button("life", mode == "life") button("plasma", mode == "plasma") button("fire", mode == "fire") button("rain", mode == "rain")
	l = l "%{r}" (mode == "life" ? "%{F#8f8a80}" alive " alive  %{F-}" : "") button(paused ? "go" : "pause", 0) button("clear", 0) button("quit", 0)
	if (l != washead) { print l | title; fflush(title); washead = l }
}
function seed(	i) {
	for (i = 0; i < cols * rows; i++) { age[i] = rand() < 0.28 ? 1 : 0; hot[i] = 0; px[i] = 0 }
	still = 0
}
function life(	x, y, i, n, u, d, l, r) {
	alive = 0
	for (y = 0; y < rows; y++) {
		u = ((y + rows - 1) % rows) * cols; d = ((y + 1) % rows) * cols; n = y * cols
		for (x = 0; x < cols; x++) {
			l = (x + cols - 1) % cols; r = (x + 1) % cols
			i = (age[u+l]>0) + (age[u+x]>0) + (age[u+r]>0) + (age[n+l]>0) + (age[n+r]>0) + (age[d+l]>0) + (age[d+x]>0) + (age[d+r]>0)
			nxt[n+x] = (i == 3 || i == 2 && age[n+x] > 0) ? age[n+x] + 1 : 0
		}
	}
	for (i = 0; i < cols * rows; i++) {
		if (nxt[i] > 0) { alive++; px[i] = nxt[i] > 25 ? 6 : 31 - nxt[i] }	# cooler with age
		else px[i] = age[i] > 0 ? 4 : px[i] > 0 && px[i] < 5 ? px[i] - 1 : 0	# a glow where one was
		age[i] = nxt[i]
	}
	# nothing new for long: something falls in
	still = (alive == was || alive == was2) ? still + 1 : 0
	was2 = was; was = alive
	if (still > 25) { for (i = 0; i < cols * rows / 8; i++) age[int(rand() * cols * rows)] = 1; still = 0 }
}
function plasma(	x, y, i, v, a, b) {
	for (x = 0; x < cols; x++) { sx[x] = sin(x * 0.17 + t * 0.11) }
	for (y = 0; y < rows; y++) {
		a = sin(y * 0.23 - t * 0.07); b = (y - rows/2) * (y - rows/2) * 3
		for (x = 0; x < cols; x++) {
			v = sx[x] + a + sin((x + y) * 0.13 + t * 0.09) + sin(sqrt((x - cols/2)*(x - cols/2) + b) * 0.35 - t * 0.2)
			px[y*cols+x] = int((v + 4) * 3.99)
		}
	}
}
function fire(	x, y, i, v) {
	for (x = 0; x < cols; x++) hot[(rows-1)*cols+x] = rand() < 0.6 ? 31 : 12
	for (y = 0; y < rows - 1; y++) for (x = 0; x < cols; x++) {
		i = (y + 1) * cols + (x + int(rand() * 3) - 1 + cols) % cols
		v = (hot[i] + hot[(y+1)*cols+x]) / 2 - rand() * 60 / rows
		hot[y*cols+x] = v > 0 ? v : 0
	}
	for (i = 0; i < rows * cols; i++) px[i] = int(hot[i])
}
function rain(	x, y, i, v) {
	for (i = 0; i < rows * cols; i++) if (hot[i] > 0) hot[i] = hot[i] > 3 ? hot[i] - 3 : 0
	for (x = 0; x < cols; x++) {
		if (!(x in drop) || drop[x] >= rows + 4) { drop[x] = -int(rand() * rows); fall[x] = 0.35 + rand() * 0.9 }
		drop[x] += fall[x]; y = int(drop[x])
		if (y >= 0 && y < rows) hot[y*cols+x] = 31
	}
	for (i = 0; i < rows * cols; i++) px[i] = int(hot[i])
}
function show(	x, y, l, k, p) {
	for (y = 0; y < rows; y++) {
		l = ""; k = y * cols
		for (x = 0; x < cols; x++) {
			p = px[k+x]
			l = l "%{A:" x "," y "}%{A3:g" x "," y "}%{P#" pal[mode, p] "} %{P-} %{A}%{A}"
		}
		if (l != old[y]) { print "%{A4:faster}%{A5:slower}" l "%{A}%{A}" | cmd[y]; fflush(cmd[y]); old[y] = l }
	}
}
# The next tick is asked for when this picture is done: no more than it can.
# The loop at the end sleeps, not a child of awk: that would keep the pipes to
# the bars open, and them on the screen, after the end.
function tick() { print wait; fflush() }

BEGIN {
	srand(); mode = "life"; wait = 0.12; top = 60
	ramp("life", "24 26 36  30 60 110  20 150 150  120 220 130  255 214 90  255 250 225")
	ramp("plasma", "30 20 70  120 30 150  235 70 110  255 170 70  250 240 170  90 200 190  30 60 150")
	ramp("fire", "20 18 24  90 16 20  210 50 16  250 150 30  255 230 120  255 255 235")
	ramp("rain", "16 22 24  8 70 50  20 160 90  120 240 150  235 255 240")
	title = sprintf("p9ui :bar -layer %s -anchor top -reserve 0 -size %dx30 -margin %d,0,0,0 -pad 8 -fontsize 12 -bg 0b0c12f0 >&3", layer, cols * 14 + 12, top)
	for (y = 0; y < rows; y++) cmd[y] = row(y)
	seed(); show(); head(); tick()
}
$0 == "tick" {
	if (!paused) {
		t++
		if (mode == "life") life(); else if (mode == "plasma") plasma(); else if (mode == "fire") fire(); else rain()
		show(); head()
	}
	tick(); next
}
$0 == "quit" { exit }
$0 == "pause" || $0 == "go" { paused = !paused; head(); next }
$0 == "clear" { for (i = 0; i < cols * rows; i++) age[i] = hot[i] = px[i] = 0; alive = 0; show(); head(); next }
$0 == "faster" { wait = wait > 0.05 ? wait / 1.4 : wait; next }
$0 == "slower" { wait = wait < 2 ? wait * 1.4 : wait; next }
/^(life|plasma|fire|rain)$/ { if (mode != $0 || mode == "life") { mode = $0; seed() }; show(); head(); next }
/^g?[0-9]+,[0-9]+$/ {
	n = split(/^g/ ? "1,0 2,1 0,2 1,2 2,2" : mode == "life" ? "0,0" : "0,0 1,0 0,1 1,1", s, " ")
	sub(/^g/, ""); split($0, at, ",")
	for (i = 1; i <= n; i++) {
		split(s[i], d, ","); k = ((at[2] + d[2]) % rows) * cols + (at[1] + d[1]) % cols
		if (n == 1 && age[k] > 0) age[k] = px[k] = 0; else { age[k] = 1; hot[k] = px[k] = 31 }
	}
	still = 0; show()
}' <&3 | while read -r wait; do sleep "$wait"; echo tick >&3; done
