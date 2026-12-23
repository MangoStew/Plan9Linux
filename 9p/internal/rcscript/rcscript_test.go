package rcscript

import (
	"reflect"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	cmd := []string{"echo", "it's", "a b", "", "$x", "two\nlines"}
	s, err := Read(CPU("/usr/glen da", cmd))
	if err != nil || s.Kind != KCPU || s.Var("dir") != "/usr/glen da" || !reflect.DeepEqual(s.Vars["cmd"], cmd) {
		t.Fatalf("%+v %v", s, err)
	}
	if s, err = Read(CPU("/", nil)); err != nil || len(s.Vars["cmd"]) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = Read(Export("pub", "", []string{"-a", "-c"}, nil))
	if err != nil || s.Kind != KExport || s.Var("sname") != "pub" || s.Var("mtpt") != "" || len(s.Vars["mopt"]) != 2 {
		t.Fatalf("%+v %v", s, err)
	}
	if s, err = Read(Import("/n/it's")); err != nil || s.Kind != KImport || s.Var("tree") != "/n/it's" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestRefuse(t *testing.T) {
	for _, s := range []string{
		"", "tree=/net", "rm -rf /", "tree=/net\nrm -rf /\n" + exportfs, "tree=`{cat /etc/passwd}\n" + exportfs,
		"tree=/net\n" + exportfs + "\nrm x", "tree=(/a /b)\n" + exportfs, "tree='/net\n" + exportfs,
		"dir=/\ncmd=(a $b)\n" + cpuServer, "fn server { rm x }\nserver", "x=1; y=2",
	} {
		if r, err := Read(s); err == nil {
			t.Errorf("%q: read as %+v", s, r)
		}
	}
}

// As rc prints the function (plan9port's; 9front's is close to it).
const printed = `fn server {mount -nc /fd/0 /mnt/term || exit;bind -q /mnt/term/dev/cons /dev/cons;</mnt/term/fd/10 >/mnt/term/fd/11 >[2]/mnt/term/fd/12 {~ $#dir 0 || cd $"dir || >[1=2]echo 'can''t change directory: '^$"dir;switch ($#cmd) {case 0;cmd=(rc -li);case 1;cmd=(rc -lc $cmd);case *;cmd=(rc -lc '$*' $cmd)};rm -f /env/^(cmd dir 'fn#server');service=cpu exec $cmd}&;if(test -d /mnt/term/mnt/cpunote){rfork e;mainproc=$apid;rm -f /mnt/term/env/rfailed;</mnt/term/mnt/cpunote/data >/proc/^$mainproc^/notepg {cat;echo -n hangup}&;noteproc=$apid;wait $mainproc;>/mnt/term/env/rstatus >[2]/dev/null echo -n $status;>/proc/^$noteproc^/notepg echo -n hangup}}`

func TestPrinted(t *testing.T) {
	s, err := Read("dir=/usr/glenda\ncmd=(ls -l)\n" + printed + "\nserver\n")
	if err != nil || s.Kind != KCPU || len(s.Vars["cmd"]) != 2 {
		t.Fatalf("%+v %v", s, err)
	}
}
