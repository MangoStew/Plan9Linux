package panel

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

// fontconfig is asked once for a font, whatever its sizes.
func TestFontOnce(t *testing.T) {
	d := t.TempDir()
	sh, err := exec.LookPath("sh") // Guix builds have no /bin/sh
	if err != nil {
		t.Skip(err)
	}
	os.WriteFile(d+"/a.ttf", goregular.TTF, 0600)
	os.WriteFile(d+"/fc-match", []byte("#!"+sh+"\necho x >>"+d+"/asked\nprintf '0 %s' "+d+"/a.ttf\n"), 0700)
	t.Setenv("PATH", d+string(filepath.ListSeparator)+os.Getenv("PATH"))
	var w [2]float64
	for i, size := range []float64{10, 20} {
		f, err := OpenFont("only in TestFontOnce", size)
		if err != nil {
			t.Fatal(err)
		}
		w[i] = f.Width("wide")
	}
	if w[1] < 1.9*w[0] || w[1] > 2.1*w[0] {
		t.Errorf("widths %v", w)
	}
	if b, _ := os.ReadFile(d + "/asked"); string(b) != "x\n" {
		t.Errorf("asked %q", b)
	}
}
