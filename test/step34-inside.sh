# The part of step34-view.sh that runs in the VM, as root: one of those
# below, $PART: windows, hand, without, greetd, guest (shadow), guestbb (busybox).
. /t/env
echo	# after what the firmware printed
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
t() { eval "$1"; }
waitfor() { for i in $(seq 80); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }

mkdir -p /etc/pam.d /usr/local/bin /home/ann /home/eve /mnt/a /mnt/b /var /bin
ln -s "$(readlink /t/bash)" /bin/sh
ln -s "$(readlink /t/bash)" /bin/bash
for f in p9 p9d p9mountd p9wm; do install -m 755 /t/bin/$f /usr/local/bin/; done
install -m 4755 /t/bin/p9view /usr/local/bin/
install -m 4755 $SUDO /usr/local/bin/sudo
printf 'root:x:0:0::/:/bin/sh\nann:x:1000:1000::/home/ann:/bin/sh\neve:x:1001:1001::/home/eve:/bin/sh\n' >/etc/passwd
printf 'root:x:0:\np9:x:90:ann\nwheel:x:91:ann\nann:x:1000:\neve:x:1001:\n' >/etc/group
echo 'passwd: files' >/etc/nsswitch.conf
printf 'root ALL=(ALL) ALL\n%%wheel ALL=(ALL) NOPASSWD: ALL\n' >/etc/sudoers; chmod 440 /etc/sudoers
for w in auth account session; do echo "$w required $PAM/pam_permit.so"; done >/etc/pam.d/sudo
cp /etc/pam.d/sudo /etc/pam.d/other
chown 1000:1000 /home/ann; chown 1001:1001 /home/eve
export UM="$UTIL/bin/mount" UU="$UTIL/bin/umount"
as() { w=$1; shift; case $w in ann) g=90,91; i=1000;; eve) g=; i=1001;; esac
	chroot --skip-chdir --userspec=$i:$i --groups=$g / env HOME=/home/$w USER=$w "$@"; }

export P9SRV=/tmp/s NAMESPACE=/tmp/ns
as ann mkdir /tmp/s /tmp/ns /tmp/o
p9mountd -group p9 -share 2>/tmp/mountd.log &
MD=$!
as ann p9d -srv /tmp/s 2>/tmp/p9d.log &
waitfor '[ -S /tmp/s/p9d ] && [ -S /run/p9mountd.sock ]' || { echo "0 passed, 1 failed: no p9d or p9mountd"; cat /tmp/*.log; exit; }
cat >/tmp/prog <<'X'
#!/bin/sh
# what a window's program finds; then it does what it is told in $winid.do
o=/tmp/o/$winid
ls -l /proc/$$/fd >$o.fds	# before any of our own
{
	echo "winid" $(cat /wm/winid)
	echo "sudo $(sudo -n id -u 2>&1)"
	grep -E '^(Uid|Gid|Groups|CapPrm|CapEff|CapAmb|CapInh|NoNewPrivs)' /proc/self/status
	echo "ld $LD_LIBRARY_PATH tmp $TMPDIR odd ${ODD}"
	echo "left ${wmpass-none} ${P9VIEW-none}"
	echo "ns $(readlink /proc/self/ns/mnt) $(readlink /proc/self/ns/user)"
	echo "label $(echo hello >/wm/label && cat /wm/label)"
} >$o.tmp 2>&1
mv $o.tmp $o
echo $$ >$o.pid
while :; do
	if [ -e $o.do ]; then mv $o.do $o.doing; sh $o.doing >$o.r 2>&1; echo "=$?" >>$o.r; mv $o.r $o.res; fi
	sleep 0.1
done
X
chmod 755 /tmp/prog
# in N COMMAND: run it in window N; its output, and =status
in_() { rm -f /tmp/o/$1.res; echo "$2" >/tmp/o/x; mv /tmp/o/x /tmp/o/$1.do; waitfor "[ -e /tmp/o/$1.res ]"; cat /tmp/o/$1.res; }
run() {
	(cd /home/ann && LD_LIBRARY_PATH=/tmp/none TMPDIR=/tmp/ ODD='a=b
c' as ann p9wm -b headless -size 640x480 -init none -ns -term /tmp/prog 2>/tmp/wm.log) &
	waitfor '[ -S /tmp/s/wsys ]'; sleep 1
}
o=/tmp/o/1
W="as ann 9p -a unix!/tmp/s/wsys"
c() { echo "$*" | $W write ctl; }
if [ $PART = windows ]; then
run
c new; c new
waitfor '[ -e /tmp/o/1.pid ] && [ -e /tmp/o/2.pid ]'
check "each window has its own /wm" t "grep -qx 'winid 1' $o && grep -qx 'winid 2' /tmp/o/2"
check "sudo works in a window"      grep -qx 'sudo 0' $o
check "its files can be written"    grep -qx 'label hello' $o
check "the program is the user"     t "[ \"\$(grep -E '^[UG]id' $o | tr -s '\t' ' ' | tr '\n' ' ')\" = 'Uid: 1000 1000 1000 1000 Gid: 1000 1000 1000 1000 ' ]"
check "with the user's groups"      t "tr '\t' ' ' <$o | grep -qE '^Groups: *90 91 '"
check "and no capabilities"         t "[ \$(grep -c '^Cap.*0000000000000000' $o) = 4 ] && grep -q 'NoNewPrivs:.0' $o"
check "the environment is whole"    t "grep -qx 'ld /tmp/none tmp /tmp/ odd a=b' $o && grep -qx c $o && grep -qx 'left none none' $o"
check "no files of the helper's"    t "! awk '\$9 > 2 && \$9 != 255 && \$9 != 1' $o.fds | grep -v '/fd\$' | grep -E 'socket|memfd|/wm|-> /\$' || { cat $o.fds; false; }"
check "a mount namespace, no user namespace" t "! grep -qF \$(readlink /proc/self/ns/mnt) $o && grep -qF \$(readlink /proc/self/ns/user) $o"
check "the host's /wm is empty"     t "[ -d /wm ] && [ -z \"\$(ls -A /wm)\" ] && [ \"\$(stat -c '%u %g %a' /wm)\" = '0 0 755' ]"
check "the mount is nosuid, nodev"  t "in_ 1 'cat /proc/self/mountinfo' | grep ' /wm .*- 9p ' | grep -q 'nosuid,nodev'"

# ---- mounts of root's ----
check "sudo mount in a window is the machine's" t "in_ 1 'sudo -n $UM -t tmpfs t1 /mnt/a' | grep -qx =0 && grep -q ' /mnt/a ' /proc/self/mountinfo && in_ 2 'cat /proc/self/mountinfo' | grep -q ' /mnt/a '"
$UM -t tmpfs t2 /mnt/b
check "one from outside is seen in a window" t "in_ 1 'cat /proc/self/mountinfo' | grep -q ' /mnt/b '"
check "sudo umount /wm: only that window's" t "in_ 1 'sudo -n $UU -l /wm; ls /wm; cat /proc/self/mountinfo' >/tmp/u; in_ 2 'echo \$(cat /wm/winid)' >/tmp/u2; ! grep -q ' - 9p p9!/wm' /tmp/u && grep -qx 2 /tmp/u2 || { cat /tmp/u /tmp/u2; false; }"

# ---- what the user can't do there ----
cp "$UTIL/bin/mount" /tmp/mount; cp "$UTIL/bin/umount" /tmp/umount; chmod 755 /tmp/mount /tmp/umount
check "no bind over /etc/sudoers"   t "in_ 2 '/tmp/mount --bind /tmp/prog /etc/sudoers' | grep -qvx =0 && ! cmp -s /tmp/prog /etc/sudoers && in_ 2 'cat /proc/self/mountinfo' | grep -vq sudoers"
check "no umount"                   t "! in_ 2 '/tmp/umount /wm' | grep -qx =0"
check "p9 mount says to use rfork"  t "in_ 2 'p9 mount /tmp/s/wsyswin /mnt new' | grep -q 'under rfork'"
r=$(in_ 2 'p9 rfork sh -c "p9 bind /home /mnt && ls /mnt; echo id \$(cat /wm/winid); sudo -n id -u"')
check "p9 rfork there: bind works, /wm stays, no sudo" t "echo \"\$r\" | grep -qx ann && echo \"\$r\" | grep -qx 'id 2' && ! echo \"\$r\" | grep -qx 0 || { echo \"\$r\"; false; }"
r=$(in_ 2 'wmpass=new p9 view sh -c "echo \$(cat /wm/winid); sudo -n id -u; grep -c \" /wm \" /proc/self/mountinfo"')
check "a view in a view replaces it" t "[ \"\$(echo \"\$r\" | tr -d ' ' | tr '\n' ' ')\" = '3 0 2 =0 ' ] || { echo \"\$r\"; false; }"

p=$(cat /tmp/o/2.pid)
echo delete | $W write win/2/ctl
check "delete ends the program"     waitfor "[ ! -e /proc/$p ]"
c quit; sleep 1
check "nothing stays mounted on /wm" t "! grep -q ' /wm ' /proc/self/mountinfo"
fi

if [ $PART = hand ]; then
# ---- the helper by hand: always the user, never a mount ----
cat >/tmp/who <<'X'
#!/bin/sh
export PATH=/usr/local/bin:@PATH@
echo "$P9VIEW"
echo "who $(id -u) $(id -g) $(grep -E '^(Uid|Gid)' /proc/self/status | tr -s '\t\n' ' ')"
echo "cap $(grep CapEff /proc/self/status)"
grep ' /wm .*- 9p ' /proc/self/mountinfo
exit 0
X
sed -i "s|@PATH@|$PATH|" /tmp/who; chmod 755 /tmp/who
# user, what it should say, then a shell command that runs $v
abuse() { d=$1 u=$2 say=$3; i=1000; [ $u = ann ] || i=1001
	r=$(as $u v=/usr/local/bin/p9view bash -c "$4" 2>&1)
	check "by hand: $d" t 'echo "$r" | grep -qE "$say" && echo "$r" | grep -qx "who $i $i Uid: $i $i $i $i Gid: $i $i $i $i " && echo "$r" | grep -q "cap.*0000000000000000" && ! echo "$r" | grep -q " - 9p " || { echo "$r"; false; }'; }
abuse "no such fd"          ann 'P9VIEW=|to p9mountd|Bad file' '$v 77 /tmp/who'
abuse "fd is not a number"  ann 'bad fd' '$v 7x /tmp/who'
abuse "fd 0"                ann 'bad fd' '$v 0 /tmp/who'
abuse "negative fd"         ann 'bad fd' '$v -1 /tmp/who'
abuse "fd is a file"        ann 'not a socket' '$v 7 /tmp/who 7</etc/passwd'
abuse "fd is p9mountd's"    ann 'uid 0' 'python3 -c "
import socket,os
s=socket.socket(socket.AF_UNIX); s.connect(\"/run/p9mountd.sock\"); os.set_inheritable(s.fileno(),True)
os.execv(\"/usr/local/bin/p9view\",[\"p9view\",str(s.fileno()),\"/tmp/who\"])"'
abuse "a server that isn't p9d" ann 'is not p9d' 'python3 -c "
import socket,os
a,b=socket.socketpair(); os.set_inheritable(a.fileno(),True)
os.execv(\"/usr/local/bin/p9view\",[\"p9view\",str(a.fileno()),\"/tmp/who\"])"'
abuse "JSON in the name"    ann 'bad attach name' 'wmpass="x\",\"label\":\"y" $v 7 /tmp/who 7</dev/null'
abuse "a long name"         ann 'bad attach name' 'wmpass=$(printf %0200d 1) $v 7 /tmp/who 7</dev/null'
abuse "closed 0, 1, 2"      ann 'not a socket' 'exec 9>&1; $v 7 /bin/sh -c "exec >&9; . /tmp/who" 7</etc/passwd <&- >&- 2>&-'
abuse "few files allowed"   ann '.' 'ulimit -Sn 5; exec $v 4 /bin/sh -c "ulimit -Sn 64; . /tmp/who" 4</etc/passwd'
abuse "another socket in P9MOUNTD" ann 'not a socket' 'P9MOUNTD=/tmp/fake $v 7 /tmp/who 7</etc/passwd'
abuse "not in group p9"     eve 'p9mountd.sock: Permission denied' '$v 7 /tmp/who 7</etc/passwd'
check "by hand: a relative program is refused" t "as ann p9view 7 who 2>&1 | grep -q usage"
as ann bash -c 'echo "void _init(void){}" >/dev/null; LD_PRELOAD=/tmp/x.so LD_DEBUG=libs p9view 7 /tmp/who 7</etc/passwd' >/tmp/ld 2>&1
check "by hand: LD_ variables do nothing" t "! grep -qE 'calling init|x.so' /tmp/ld"
for bad in 'ln -s /etc /wm' 'install -d -o 1000 /wm' 'install -d -m 777 /wm' 'touch /wm'; do
	mv /wm /wm.ok; $bad
	abuse "/wm by '$bad'" ann 'only root can write' '$v 7 /tmp/who 7</etc/passwd'
	rm -rf /wm; mv /wm.ok /wm
done
rmdir /wm 2>/dev/null
abuse "umask 0, no /wm yet" ann 'not a socket' 'umask 0; $v 7 /tmp/who 7</etc/passwd'
check "/wm is made for root alone"  t "[ \"\$(stat -c '%u %g %a' /wm)\" = '0 0 755' ]"
check "nothing by a user's own copy" t "cp /usr/local/bin/p9view /tmp/cp && chmod 755 /tmp/cp && as ann /tmp/cp 7 /tmp/who 7</etc/passwd | grep -q 'not setuid'"

fi

if [ $PART = without ]; then
# ---- doing without ----
again() { rm -rf /tmp/o/* /tmp/s/wsys*; run; c new; waitfor '[ -e /tmp/o/1.pid ]'; }
done_() { c quit; sleep 1; }
chmod u-s /usr/local/bin/p9view; again
check "not setuid: /wm by rfork, no sudo" t "grep -qx 'winid 1' $o && ! grep -qx 'sudo 0' $o"
done_; chmod u+s /usr/local/bin/p9view
export P9VIEW=none; again; unset P9VIEW
check "P9VIEW=none: the same"       t "grep -qx 'winid 1' $o && ! grep -qx 'sudo 0' $o && grep -qx 'left none none' $o"
done_
rm -rf /wm; touch /wm; again
check "no use of /wm: rfork, and the log says why" t "! grep -qx 'sudo 0' $o && grep -q 'using rfork' /tmp/wm.log"
done_; rm /wm
$UM --make-rprivate /; again
check "a machine whose mounts are private" t "grep -qx 'winid 1' $o && grep -qx 'sudo 0' $o && ! grep -q ' /wm ' /proc/self/mountinfo"
done_
fi
case $PART in guest*)	# p9invite, and what a guest can do
case $PART in guest) PATH=$SHADOW/bin:$SHADOW/sbin:$PATH;; guestbb) mkdir /bb; for c in adduser addgroup deluser chpasswd; do ln -sf $BUSYBOX /bb/$c; done; PATH=/bb:$PATH;; esac
mkdir -p /usr; ln -s $GUIX_ENVIRONMENT/bin /usr/bin
of() { grep -lE "^Uid:.*[[:space:]]$1([[:space:]]|$)" $(grep -LE '^State:.*Z' /proc/[0-9]*/status) 2>/dev/null; }	# a user number's programs
runs() { for p in $(of $1); do tr '\0' ' ' <${p%status}cmdline; echo; done | grep -q "$2"; }
for f in p9desk p9invite p9run p9msg; do install -m 755 /t/bin/$f /usr/local/bin/; done
$BUSYBOX ifconfig lo 127.0.0.1 up
printf 'root:*:19000:0:99999:7:::\nann:*:19000:0:99999:7:::\n' >/etc/shadow; chmod 600 /etc/shadow
echo 'sshd:x:74:74::/var/empty:/bin/false' >>/etc/passwd; mkdir -p /var/empty /etc/ssh; chmod 755 /home /var/empty
echo ann-only >/home/ann/secret; chmod 700 /home/ann; chmod 755 /home/eve
ssh-keygen -q -t ed25519 -N '' -f /etc/ssh/ssh_host_ed25519_key
as ann mkdir -m 700 /home/ann/.ssh; as ann ssh-keygen -q -t ed25519 -N '' -f /home/ann/.ssh/id_ed25519
echo "127.0.0.1 $(cat /etc/ssh/ssh_host_ed25519_key.pub)" >/home/ann/.ssh/known_hosts; chown 1000 /home/ann/.ssh/known_hosts
printf 'ListenAddress 127.0.0.1\nHostKey /etc/ssh/ssh_host_ed25519_key\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nSetEnv PATH=/usr/bin:/bin\n' >/etc/ssh/sshd_config
$(command -v sshd) -e -f /etc/ssh/sshd_config 2>/tmp/sshd.log
K=$(cat /home/ann/.ssh/id_ed25519.pub)
check "not for others than root"    t '! as ann p9invite "$K" 2>/tmp/e && grep -q "only root" /tmp/e'
check "no key, no user"             t '! p9invite "ssh-ed25519 nonsense" && ! p9invite "$K
restrict $K" && ! p9invite -n "a:b" "$K" && ! grep -q ^p9- /etc/passwd'
check "invited"                     t 'p9invite -n "a friend" "$K" >/tmp/inv 2>&1'
G=$(sed -n 's/.*p9desk \(p9-[a-z0-9]*\)@.*/\1/p' /tmp/inv)
check "in its own group, and p9"    t '[ "$(id -Gn $G)" = "$G p9" ]'
check "listed, with the label"      t '[ "$(p9invite -l)" = "$G	a friend" ]'
check "open homes are told of"      t 'grep -q "/home/eve" /tmp/inv && ! grep -q "into.*/home/ann" /tmp/inv'
check "it is told this machine's key" t 'grep -qF "$(ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub | cut -d" " -f2)" /tmp/inv'
(cd /home/ann && as ann p9wm -b headless -size 800x600 -init none -term 'sleep 600' 2>/tmp/wm.log) &
waitfor '[ -S /tmp/s/wsyswin ]'
cat >/tmp/gprog <<'X'
#!/bin/sh
{ id -un; id -Gn; pwd; ls /mnt/term; cat /home/ann/secret; echo "ann $?"; ls /tmp/s; echo "srv $?"; sudo -n id -u; echo "sudo $?"; } >/tmp/guest.out 2>&1
mv /tmp/guest.out /tmp/guest.done
sleep 600
X
chmod 755 /tmp/gprog; chmod 700 /tmp/s
(cd /home/ann && as ann p9desk -sound=false -mic=false $G@127.0.0.1 -init none -term /tmp/gprog 2>/tmp/desk.log; echo $? >/tmp/desk.rc) &
U=$(id -u $G)
waitfor 'runs $U p9wm'
check "a desktop, as the guest"     t 'runs $U p9wm && [ -n "$($W ls win)" ]'
$W write win/$($W ls win | head -n 1)/ctl <<X
current
X
Sg=$(ls -d /tmp/p9desk.*/srv | head -n 1); waitfor "echo new | 9p -a unix!$Sg/wsys write ctl"
waitfor '[ -e /tmp/guest.done ]'
check "its programs are the guest"  t '[ "$(head -n 1 /tmp/guest.done)" = $G ] && grep -qx "/home/$G" /tmp/guest.done'
check "it has the window, not our files" t 'grep -qx wm /tmp/guest.done && ! grep -qE "^(home|etc)$" /tmp/guest.done'
check "nor those of others"         t 'grep -qx "ann [1-9]*" /tmp/guest.done && ! grep -q ann-only /tmp/guest.done && grep -qx "srv [1-9]*" /tmp/guest.done'
check "nor sudo"                    t 'grep -qx "sudo [1-9]*" /tmp/guest.done'
check "its key opens no shell"      t '! as ann timeout 5 ssh $G@127.0.0.1 "echo a shell" </dev/null 2>/dev/null | grep -q "a shell"'
check "nor a tunnel"                t 'as ann timeout 5 ssh -v -N -o ExitOnForwardFailure=yes -R 7777:127.0.0.1:22 $G@127.0.0.1 2>&1 | grep -qi "remote port forwarding failed"'
check "only a guest can be deleted" t '! p9invite -d ann && ! p9invite -d root && ! p9invite -d p9-none && grep -q ^ann: /etc/passwd'
check "deleted, while it is there"  t 'p9invite -d $G >/tmp/del 2>&1 && ! grep -q ^$G: /etc/passwd && [ ! -e /home/$G ] && [ -z "$(p9invite -l)" ]'
check "its programs have ended"     t '[ -z "$(of $U)" ]'
check "and left nothing in /tmp"    t '[ -z "$(find /tmp -user $U)" ]'
check "and ann's window is gone"    waitfor '[ -s /tmp/desk.rc ] && [ -z "$($W ls win)" ]'
check "the key opens nothing now"   t '! as ann timeout 5 ssh $G@127.0.0.1 </dev/null'
check "the others are as they were" t '[ "$(cat /home/ann/secret)" = ann-only ] && [ -d /home/eve ]'
[ $fail = 0 ] || for f in inv del wm.log desk.log sshd.log guest.done mountd.log; do echo "--- $f"; tail -n 12 /tmp/$f; done
esac
if [ $PART = greetd ]; then
for f in p9greet p9ui p9msg p9run; do install -m 755 /t/bin/$f /usr/local/bin/; done
mkdir -p /etc/greetd /usr/share/wayland-sessions /home/greeter /var/run
cp /t/bin/p9wm.desktop /usr/share/wayland-sessions/
echo 'greeter:x:900:900::/home/greeter:/bin/sh' >>/etc/passwd; echo 'greeter:x:900:' >>/etc/group
chown 900:900 /home/greeter
right=' pass "x '
cat >/usr/local/bin/pwcheck <<X
#!/bin/sh
export PATH=$PATH
echo "\$PAM_USER" >>/tmp/tried
[ "\$(tr -d '\\0')" = '$right' ]
X
cat >/usr/local/bin/session <<X
#!/bin/sh
export PATH=$PATH
echo "\$(id -un) \$HOME [\$1] \$XKB_DEFAULT_LAYOUT \$P9LOGIN" >>/tmp/in
while [ ! -e /tmp/out ]; do sleep 0.1; done
X
cat >/usr/local/bin/greet <<X
#!/bin/sh
export PATH=$PATH P9SRV=/tmp/g NAMESPACE=/tmp/gns XKB_DEFAULT_LAYOUT=us
mkdir -p /tmp/gns
exec p9greet -b headless -session "Test=exec /usr/local/bin/session 'a  b'" -session "Two=exec /usr/local/bin/session two"
X
chmod 755 /usr/local/bin/pwcheck /usr/local/bin/session /usr/local/bin/greet
cat >/etc/pam.d/greetd <<X
auth required $PAM/pam_exec.so quiet expose_authtok /usr/local/bin/pwcheck
auth required $PAM/pam_permit.so
account required $PAM/pam_permit.so
session required $PAM/pam_permit.so
X
cp /etc/pam.d/other /etc/pam.d/greetd-greeter
printf '[terminal]\nvt = 1\n[default_session]\ncommand = "/usr/local/bin/greet"\nuser = "greeter"\n' >/etc/greetd/config.toml
touch /tmp/tried /tmp/in; chmod 666 /tmp/tried /tmp/in
# as init would: it ends when its greeter does
(while [ ! -e /tmp/end ]; do $GREETD --config /etc/greetd/config.toml; sleep 0.3; done) >/tmp/wm.log 2>&1 &
# not the dead: nobody here waits for them
pidof_() { for p in /proc/[0-9]*; do read -r c <$p/comm && [ "$c" = $1 ] && [ -n "$(tr -d "\0" <$p/cmdline)" ] && echo ${p##*/}; done 2>/dev/null; }
g() { P9SRV=/tmp/g p9msg "$@"; }
screen() { for i in $(9p -a unix!/tmp/g/wsys ls ui 2>/dev/null | grep '^[0-9]'); do g -r ui/$i/draw 2>/dev/null; done; }
ready() { waitfor 'screen | grep -q "Shut down"' && sleep 1.5; }
check "greetd starts p9greet, with its screen" ready
check "p9wm is offered once, by p9wm.desktop too" t '[ "$(g -r login/sessions | tr "\n" ,)" = Test,Two,p9wm, ]'
check "who can log in"              t 'g -r login/users | grep -q ^ann'
wins() { 9p -a unix!/tmp/g/wsys ls win; }
before=$(wins)
for b in 4 1 2; do g mouse 5 5 $b; g mouse 5 5 0; done; sleep 0.2
check "a click elsewhere opens nothing" t '[ "$(wins)" = "$before" ]'
check "bad words are refused"       t '! g -w login/ctl run sh && ! g -w login/ctl start sh && ! g -w login/ctl user'
g key wrong; g rune 10
check "a wrong password: PAM is asked" waitfor 'grep -qx ann /tmp/tried'
check "and it says so"              waitfor 'screen | grep -q "right. Try"'
check "nobody is in"                t '[ ! -s /tmp/in ]'
g rune 63488; g key x; g rune 10
check "down: another user"          waitfor 'grep -qx eve /tmp/tried'
waitfor 'screen | grep -q "right. Try"'; g rune 61454
g key "$right"
check "dots, not letters"           t 'waitfor "[ \$(screen | grep -c \"radius 4\") = 9 ]" && ! screen | grep -q "pass"'
g rune 10
check "the right one: a session"    waitfor '[ -s /tmp/in ]'
check "as the user, words and keyboard kept, P9LOGIN set" t 'grep -qx "ann /home/ann \[a  b\] us 1" /tmp/in || { cat /tmp/in; false; }'
check "the greeter is gone"         t '! g -r login/users'
touch /tmp/out
check "logged out: the greeter again" ready
check "it knows who was last"       t '[ "$(g -r login/last | tr "\n" ,)" = ann,Test, ]'
rm /tmp/out
g rune 61441
check "f1: the other session"       waitfor 'screen | grep -q Two'
g key "$right"; g rune 10
check "and that is what starts"     waitfor 'grep -q "^ann /home/ann .two" /tmp/in'
touch /tmp/out; ready
kill -9 $(pidof_ p9ui)
check "its p9ui killed: another"    t 'sleep 0.5; waitfor "[ -n \"\$(pidof_ p9ui)\" ]" && ready'
old=$(pidof_ p9greet); kill -9 $(pidof_ p9wm)
check "its p9wm killed: greetd ends, and init's next has a greeter" t 'waitfor "[ -n \"\$(pidof_ p9greet)\" ] && [ \"\$(pidof_ p9greet)\" != $old ]" && ready'
check "nobody got in by that"       t '[ $(wc -l </tmp/in) = 2 ]'
cat /home/greeter/.local/state/p9/greet.log >>/tmp/wm.log
check "no password in the logs"     t '! grep -rq "pass \"x" /tmp/wm.log /home/greeter'
touch /tmp/end; kill $(pidof_ greetd | sort -n | head -n 1)	# the others are its sessions
check "ended: nothing is left"       waitfor '[ -z "$(pidof_ p9greet)$(pidof_ p9ui)$(pidof_ p9wm)" ]'
fi
echo "$pass passed, $fail failed"
[ $fail = 0 ] || { echo "--- wm"; cat /tmp/wm.log 2>/dev/null; echo "--- mountd"; tail -n 20 /tmp/mountd.log; echo "--- p9d"; tail -n 5 /tmp/p9d.log; echo "--- window 1"; cat /tmp/o/1; }
