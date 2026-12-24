#!/bin/sh
# A bar at the bottom with the machine's pulse, and a drawer over it: every
# reading as a row of heat, two minutes of it. All from /proc, by bars (p9ui :bar).
#	pulse [SECONDS]		between readings, 1 if not said
# Click the graph (or anything in the middle): the drawer. The wheel over the
# bar: how often it reads. Button 3: it ends.
pipe=$(mktemp -u) && mkfifo -m 600 "$pipe" && exec 3<>"$pipe" && rm "$pipe" || exit 1

awk -v wait="${1:-1}" -v layer="${LAYER:-top}" '
function mix(l, f,	v, n, k) {
	n = split(l, v, " ") / 3 - 1; f = f < 0 ? 0 : f > 1 ? n : f * n; k = int(f); if (k >= n) k = n - 1; f -= k; k *= 3
	return sprintf("%02x%02x%02x", v[k+1] + (v[k+4]-v[k+1])*f, v[k+2] + (v[k+5]-v[k+2])*f, v[k+3] + (v[k+6]-v[k+3])*f)
}
function bytes(n) {
	if (n < 1000) return sprintf("%3dB", n)
	n /= 1024; if (n < 1000) return sprintf(n < 10 ? "%.1fK" : "%3dK", n)
	n /= 1024; if (n < 1000) return sprintf(n < 10 ? "%.1fM" : "%3dM", n)
	return sprintf("%.1fG", n / 1024)
}
function one(file,	l) { l = ""; getline l <file; close(file); return l }
# note keeps v, from 0 to 1, as the newest of row k; what is how it reads
function note(k, name, v, what) {
	if (!(k in label)) { label[k] = name; order[++rows] = k }
	hist[k, n % long] = v < 0 ? 0 : v > 1 ? 1 : v; says[k] = what
}
function rate(k, v,	r) { r = (k in prev) && now > before ? (v - prev[k]) / (now - before) : 0; prev[k] = v; return r > 0 ? r : 0 }
function level(k, r) { if (r > most[k]) most[k] = r; else most[k] = most[k] * 0.995; if (most[k] < 65536) most[k] = 65536; return sqrt(r / most[k]) }

function readall(	l, f, i, sum, idle, b, rx, tx, rd, wr, tot, av) {
	split(one("/proc/uptime"), f, " "); before = now; now = f[1]; up = int(f[1]); n++
	while ((getline l <"/proc/stat") > 0) {
		if (l !~ /^cpu/) break
		split(l, f, " "); sum = 0
		for (i = 2; i <= 9; i++) sum += f[i]
		idle = f[5] + f[6]; b = (f[1] in cs) && sum > cs[f[1]] ? 1 - (idle - ci[f[1]]) / (sum - cs[f[1]]) : 0
		cs[f[1]] = sum; ci[f[1]] = idle
		if (f[1] == "cpu") cpu = b
		note(f[1], f[1] == "cpu" ? "processors" : "core " substr(f[1], 4), b, sprintf("%d%%%%", b * 100))
	}
	close("/proc/stat")
	while ((getline l <"/proc/meminfo") > 0) {
		split(l, f, " ")
		if (f[1] == "MemTotal:") tot = f[2]; else if (f[1] == "MemAvailable:") { av = f[2]; break }
	}
	close("/proc/meminfo"); mem = 1 - av / tot
	note("mem", "memory", mem, bytes((tot - av) * 1024))
	while ((getline l <"/proc/net/dev") > 0) {
		if (!sub(/:/, " ", l)) continue
		split(l, f, " "); if (f[1] != "lo") { rx += f[2]; tx += f[10] }
	}
	close("/proc/net/dev"); rx = rate("rx", rx); tx = rate("tx", tx); down = bytes(rx); out = bytes(tx)
	note("rx", "net in", level("rx", rx), down "/s"); note("tx", "net out", level("tx", tx), out "/s")
	while ((getline l <"/proc/diskstats") > 0) {	# whole disks
		split(l, f, " ")
		if (f[3] ~ /^(sd[a-z]+|vd[a-z]+|nvme[0-9]+n[0-9]+|mmcblk[0-9]+)$/) { rd += f[6] * 512; wr += f[10] * 512 }
	}
	close("/proc/diskstats"); rd = rate("rd", rd); wr = rate("wr", wr)
	note("rd", "disk read", level("rd", rd), bytes(rd) "/s"); note("wr", "disk write", level("wr", wr), bytes(wr) "/s")
	heat = one("/sys/class/thermal/thermal_zone0/temp") / 1000
	if (heat > 0) note("heat", "heat", (heat - 30) / 60, int(heat) "°")
	split(one("/proc/loadavg"), f, " "); load = f[1]; tasks = f[4]; sub(/.*\//, "", tasks)
	bat = one("/sys/class/power_supply/BAT0/capacity"); plug = one("/sys/class/power_supply/BAT0/status")
}
function spark(k, w,	i, v, l) {
	l = ""
	for (i = n - w + 1; i <= n; i++) {
		v = i > 0 && i > n - long ? hist[k, i % long] : 0
		l = l "%{F#" mix(hue, v) "}" block[int(v * 7.99) + 1]
	}
	return l "%{F-}"
}
function gauge(v, w, c,	i, l) {	# w small lights
	l = ""
	for (i = 0; i < w; i++) l = l "%{F#" (i < v * w ? mix(c, i / w) : "ffffff22") "}%{G:dot}"
	return l "%{F-}"
}
function pill(c, ink, s) { return "%{P#" c "}%{F#" ink "}" s "%{F-}%{P-} " }
function bar(	l, i, k) {
	l = "%{A:drawer}%{A3:quit}%{A4:faster}%{A5:slower}"
	l = l "%{l}" spark("cpu", 28) " "
	for (i = 1; i <= rows; i++) if ((k = order[i]) ~ /^cpu[0-7]$/) l = l pill(mix(hue, hist[k, n % long]), "101218", sprintf("%2d", hist[k, n % long] * 100))
	l = l "%{F#8d93a5} load%{F-} " load
	l = l "%{c}" gauge(mem, 12, "70 170 150  230 190 90  235 90 80") " %{F#8d93a5}memory%{F-} " says["mem"] "%{F#8d93a5}   tasks%{F-} " tasks
	l = l "%{r}%{F#6fb0f0}↓" down " " spark("rx", 10) " %{F#e08ac8}↑" out " " spark("tx", 10) " "
	if (heat > 0) l = l pill("ffffff14", mix(hue, (heat - 30) / 60), int(heat) "°")
	if (bat != "") l = l pill(bat < 20 && plug == "Discharging" ? "c0392b" : "ffffff14", "e6e9ef", (plug == "Discharging" ? "" : "+") bat "%%")
	print l "%{D:%H:%M:%S}" "%{A}%{A}%{A}%{A}" | main; fflush(main)
}
function drawer(	i, k, j, l, v, a) {
	for (i = 1; i <= rows; i++) {
		k = order[i]
		if (!(k in cmd)) cmd[k] = sprintf("p9ui :bar -layer %s -anchor bottom -reserve 0 -size 1000x20 -margin 0,0,%d,0 -pad 14 -font monospace -fontsize 11 -bg 11141ce8 -fg c9cedb >&3", layer, 10 + (rows - i) * 20)
		l = "%{l}" sprintf("%-11s", label[k])
		for (j = n - long + 1; j <= n; j++) {
			v = j > 0 ? hist[k, j % long] : 0
			l = l "%{B#" (j > 0 ? mix(hue, v) : "191d27") "} "
		}
		print "%{A:drawer}" l "%{B-}%{r}" says[k] "%{A}" | cmd[k]; fflush(cmd[k])
	}
}
function shut(	k) { for (k in cmd) close(cmd[k]); for (k in cmd) delete cmd[k] }
# The next tick is asked for when this picture is done: no more than it can.
# The loop at the end sleeps, not a child of awk: that would keep the pipes to
# the bars open, and them on the screen, after the end.
function tick() { print wait; fflush() }

BEGIN {
	long = 120; hue = "28 34 52  36 92 128  60 164 132  236 188 80  236 104 64  250 70 100"
	split("▁ ▂ ▃ ▄ ▅ ▆ ▇ █", block, " ")
	main = "p9ui :bar -layer " layer " -anchor \"bottom left right\" -size 0x34 -margin 0,14,10,14 -radius 17 -pad 16 -font monospace -fontsize 12 -bg 11141ce8 -fg e6e9ef >&3"
	readall(); bar(); tick()
}
$0 == "tick" { readall(); bar(); if (open) drawer(); tick() }
$0 == "drawer" { open = !open; if (open) drawer(); else shut() }
$0 == "faster" { if (wait > 0.15) wait /= 1.5 }
$0 == "slower" { if (wait < 20) wait *= 1.5 }
$0 == "quit" { exit }' <&3 | while read -r wait; do sleep "$wait"; echo tick >&3; done
