#!/bin/sh
# An almanac, of a dozen bars (p9ui :bar) one under another: the sky through the day, the
# month with its moons, and the year by its daylight.
#	almanac [LATITUDE LONGITUDE]	else those of the time zone's city
# Click a day, or a week of the year; the wheel turns the month; "today" goes back.
# The clock is always of today; other days have today's distance from UTC.
where=$1\ $2
if [ $# -ne 2 ]; then
	zone=$(readlink -f /etc/localtime); zone=${zone#*zoneinfo/}
	where=$(awk -v z="$zone" '$3 == z || !/^#/ && $3 == z { print $2; exit }' /usr/share/zoneinfo/zone.tab 2>/dev/null)
fi
pipe=$(mktemp -u) && mkfifo -m 600 "$pipe" && exec 3<>"$pipe" && rm "$pipe" || exit 1

# Not from awk: what that starts holds the panels' pipes, and they would stay as long.
while :; do date "+now %Y %m %d %H %M %z"; sleep 20; done >&3 2>/dev/null &
trap "kill $!" EXIT
trap "exit 1" HUP INT TERM

awk -v where="$where" -v zone="$zone" -v layer="${LAYER:-top}" '
function floor(v) { return v == int(v) || v > 0 ? int(v) : int(v) - 1 }
function mod(a, b) { return a - b * floor(a / b) }
# days since 1970, and back (Hinnant)
function days(y, m, d,	e, o) {
	if (m <= 2) y--
	e = floor(y / 400); y -= e * 400
	o = int((153 * (m + (m > 2 ? -3 : 9)) + 2) / 5) + d - 1
	return e * 146097 + y * 365 + int(y / 4) - int(y / 100) + o - 719468
}
function civil(z,	e, o, y, d, m) {	# sets Y M D
	z += 719468; e = floor(z / 146097); o = z - e * 146097
	y = int((o - int(o / 1460) + int(o / 36524) - int(o / 146096)) / 365)
	d = o - (365 * y + int(y / 4) - int(y / 100)); m = int((5 * d + 2) / 153)
	D = d - int((153 * m + 2) / 5) + 1; M = m < 10 ? m + 3 : m - 9; Y = y + e * 400 + (M <= 2)
}
function tan(v) { return sin(v) / cos(v) }
function acos(v) { return atan2(sqrt(1 - v * v), v) }
function asin(v) { return atan2(v, sqrt(1 - v * v)) }
function sun(z,	g) {	# sets decl, and noon in local hours
	g = 2 * pi * mod(z - days(2000, 1, 1), 365.2422) / 365.2422
	decl = 0.006918 - 0.399912*cos(g) + 0.070257*sin(g) - 0.006758*cos(2*g) + 0.000907*sin(2*g)
	noon = 12 + off - lon / 15 - (229.18 * (0.000075 + 0.001868*cos(g) - 0.032077*sin(g) - 0.014615*cos(2*g) - 0.040849*sin(2*g))) / 60
}
function daylight(z,	c) {	# hours; sets rise and set
	sun(z)
	c = (sin(-0.0145) - sin(lat) * sin(decl)) / (cos(lat) * cos(decl))
	c = c > 1 ? 0 : c < -1 ? pi : acos(c)
	rise = mod(noon - c * 12 / pi, 24); set = mod(noon + c * 12 / pi, 24)
	return c * 24 / pi
}
function clock(h) { h = int(h * 60 + 0.5); return sprintf("%02d:%02d", int(h / 60) % 24, h % 60) }
function phase(z) { return mod((z + 0.5 - off / 24 - 10962.7597) / 29.530588853, 1) }	# new on 2000-01-06
function mix(l, f,	v, n, k) {	# a colour from l, f from 0 to 1
	n = split(l, v, " ") / 3 - 1; f = f < 0 ? 0 : f > 1 ? n : f * n; k = int(f); if (k >= n) k = n - 1; f -= k; k *= 3
	return sprintf("%02x%02x%02x", v[k+1] + (v[k+4]-v[k+1])*f, v[k+2] + (v[k+5]-v[k+2])*f, v[k+3] + (v[k+6]-v[k+3])*f)
}
function sky(a) {	# for the sun a degrees up
	if (a < -18) return "0d1228"
	if (a < 0) return mix("13 18 40  32 38 84  92 62 118  214 104 88", (a + 18) / 18)
	return mix("240 146 84  248 206 124  150 204 226  104 178 232", a / 45)
}
function put(n, l) { if (l != old[n]) { print l | cmd[n]; fflush(cmd[n]); old[n] = l } }
function row(n, h, size, font, bg, radius) {
	cmd[n] = sprintf("p9ui :bar -layer %s -anchor \"bottom left\" -reserve 0 -size 616x%d -margin 0,0,%d,24 -pad 18 -font %s -fontsize %s -bg %s -radius %d -fg e9e4d6 >&3",
		layer, h, 24 + under, font, size, bg, radius)
	under += h
}
function button(name) { return "%{A:" name "}%{P#ffffff18}" name "%{P-}%{A} " }

function draw(	i, j, l, z, len, first, a, h, v, c, w, ph, all, wk, y0) {
	civil(day); y = Y; m = M; d = D
	y0 = days(y, 1, 1)
	put("title", "%{l}%{F#ffd98a}" d " " month[m] " " y "%{F#8f9099}   " substr(wday[mod(day + 3, 7) + 1], 1, 3) ", day " (day - y0 + 1) \
		"%{r}%{F-}%{D:%H:%M:%S}   " button("‹") button("today") button("›") button("×"))

	len = daylight(day); ph = phase(day)
	put("facts", "%{l}%{F#f0a45c}↑ " clock(rise) "   ↓ " clock(set) "%{F#b9b6aa}   " int(len) " h " int((len % 1) * 60) " min of day, " \
		sprintf("%+.1f", (len - daylight(day - 1)) * 60) " min%{r}" moon[int(ph * 8 + 0.5) % 8 + 1] ", " int((1 - cos(2 * pi * ph)) * 50 + 0.5) "%%")

	sun(day); l = ""; h = hour * 4
	for (i = 0; i < 96; i++) {
		a = asin(sin(lat) * sin(decl) + cos(lat) * cos(decl) * cos((i / 4 + 0.125 - noon) * pi / 12)) * 180 / pi
		l = l "%{B#" (day == today && i == int(h) ? "ffffff" : sky(a)) "} "
	}
	put("sky", l "%{B-}")
	l = ""
	for (i = 0; i < 24; i += 3) l = l sprintf("%02d          ", i)
	put("hours", "%{F#77798a}" l)

	first = days(y, m, 1); first -= mod(first + 3, 7)
	l = "   "
	for (j = 1; j <= 7; j++) l = l "%{P#00000000}%{F#" (j > 5 ? "d98a72" : "8f9099") "}" substr(wday[j], 1, 2) "%{P-} "
	put("names", l "%{r}%{F#8f9099}moon       ")
	for (i = 0; i < 6; i++) {
		civil(first + 7 * i + 3)
		wk = int((first + 7 * i + 3 - days(Y, 1, 1)) / 7) + 1
		l = sprintf("%%{F#5d6070}%02d ", wk); all = ""
		for (j = 0; j < 7; j++) {
			z = first + 7 * i + j; civil(z)
			c = M != m ? "4b4e5c" : j > 4 ? "e2a08c" : "e9e4d6"
			w = z == day ? "e0913a" : z == today ? "3f7d8c" : "00000000"
			if (z == day) c = "14110c"
			l = l "%{A4:‹}%{A5:›}%{A:day " z "}%{P#" w "}%{F#" c "}" sprintf("%2d", D) "%{P-} %{A}%{A}%{A}"
			ph = phase(z); v = (1 - cos(2 * pi * ph)) / 2
			all = all "%{A:day " z "}%{F#" (M != m ? "3b3e4c" : mix("70 74 92  255 236 180", v)) "}" \
				(v < 0.04 ? "○" : v > 0.96 ? "●" : v > 0.7 ? "◕" : v < 0.3 ? "◔" : ph < 0.5 ? "◑" : "◐") " %{A}"
		}
		put("week" i, l "%{r}" all)
	}

	l = ""; h = daylight(days(y, 6, 21)); a = daylight(days(y, 12, 21)); if (h < a) { v = h; h = a; a = v }
	for (i = 0; i < 53; i++) {
		z = y0 + 7 * i; v = (daylight(z) - a) / (h - a + 0.001)
		c = mix("38 44 86  86 78 140  214 122 96  250 206 110", v)
		if (day >= z && day < z + 7) c = "ffffff"
		l = l "%{A:day " z "}%{B#" c "} %{A}"
	}
	put("year", l "%{B-}")
	l = ""; j = 0
	for (i = 1; i <= 12; i++) {	# under their first weeks
		v = int((days(y, i, 1) - y0) / 7)
		for (; j < v; j++) l = l " "
		l = l "%{A:day " days(y, i, 1) "}%{F#" (i == m ? "ffd98a" : "77798a") "}" substr(month[i], 1, 3) "%{A}"; j += 3
	}
	put("months", l)
}
function turn(n) {
	civil(day); d = D; M += n
	if (M < 1) { M = 12; Y-- } else if (M > 12) { M = 1; Y++ }
	n = days(M == 12 ? Y + 1 : Y, M % 12 + 1, 1) - days(Y, M, 1)
	day = days(Y, M, d > n ? n : d)
}

BEGIN {
	pi = atan2(0, -1); place = where
	split("January February March April May June July August September October November December", month, " ")
	split("Monday Tuesday Wednesday Thursday Friday Saturday Sunday", wday, " ")
	split("new moon,waxing crescent,first quarter,waxing gibbous,full moon,waning gibbous,last quarter,waning crescent", moon, ",")
	# from the bottom up; the odd sizes make 96 quarters and 53 weeks as wide as the rest
	row("months", 24, 17.6, "monospace", "12141df2", 0)
	row("year", 16, 18.1, "monospace", "12141df2", 0)
	for (i = 5; i >= 0; i--) row("week" i, 30, 15, "monospace", "12141df2", 0)
	row("names", 28, 15, "monospace", "12141df2", 0)
	row("hours", 20, 10, "monospace", "12141df2", 0)
	row("sky", 34, 10, "monospace", "12141df2", 0)
	row("facts", 30, 13, "sans", "12141df2", 0)
	row("title", 44, 16, "sans", "1d2130f8", 0)
}
$1 == "now" {
	off = substr($7, 1, 1) (substr($7, 2, 2) + substr($7, 4, 2) / 60); off += 0
	if (split(place, p, " ") == 2) { lat = p[1] * pi / 180; lon = p[2] }
	else if (match(place, /^[+-][0-9]+/)) {	# +4154+01229, or with seconds
		a = substr(place, 1, RLENGTH); b = substr(place, RLENGTH + 1)
		lat = (substr(a, 2, 2) + substr(a, 4, 2) / 60) * (a ~ /^-/ ? -1 : 1) * pi / 180
		lon = (substr(b, 2, 3) + substr(b, 5, 2) / 60) * (b ~ /^-/ ? -1 : 1)
	} else { lat = 45 * pi / 180; lon = off * 15 }
	was = today; today = days($2 + 0, $3 + 0, $4 + 0); hour = $5 + $6 / 60
	if (day == was) day = today
	draw(); next
}
$0 == "×" { exit }
$1 == "day" { day = $2 + 0; draw() }
$0 == "today" { day = today; draw() }
$0 == "‹" { turn(-1); draw() }
$0 == "›" { turn(1); draw() }' <&3
