package main

import (
	"os"
	"strings"
	"testing"
)

func TestCPU(t *testing.T) {
	s, err := cpu()
	if err != nil {
		t.Fatal(err)
	}
	if n, _, err := ParseCPU(s); err != nil || n < 1 {
		t.Errorf("%q: %d %v", s, n, err)
	}
	if n, l, err := ParseCPU("cores 8 x\nnew thing\nload 1.5 2 3\n"); n != 8 || l != 1.5 || err != nil {
		t.Error(n, l, err)
	}
	for _, s := range []string{"", "cores 4\n", "load 1\n", "cores 0\nload 1\n", "cores 4\nload NaN\n", "cores 4\nload -1\n", "cores 4\nload Inf\n"} {
		if _, _, err := ParseCPU(s); err == nil {
			t.Errorf("%q: taken", s)
		}
	}
}

func TestMem(t *testing.T) {
	if got := mem("MemTotal: 10 kB\nMemFree: 1 kB\nMemAvailable: 5 kB\nSwapTotal: 2 kB\nSwapFree: 1 kB\n"); got != "total 10240\nfree 5120\nswap 2048 1024\n" {
		t.Errorf("%q", got)
	}
}

func TestGPU(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"renderD128", "renderD129", "card0"} {
		os.MkdirAll(d+"/"+n+"/device", 0700)
	}
	os.Symlink("../../bus/pci/drivers/amdgpu", d+"/renderD128/device/driver")
	for n, s := range map[string]string{"gpu_busy_percent": "7\n", "mem_info_vram_used": "100\n", "mem_info_vram_total": "200\n"} {
		os.WriteFile(d+"/renderD128/device/"+n, []byte(s), 0600)
	}
	if got := gpu(d); got != "renderD128 amdgpu 7 100 200\nrenderD129 - - - -\n" {
		t.Errorf("%q", got)
	}
}

func TestDisk(t *testing.T) {
	d := t.TempDir() + "/a b"
	os.Mkdir(d, 0700)
	e := strings.ReplaceAll(d, " ", `\040`)
	got := disk("/dev/x " + e + " ext4 rw 0 0\n/dev/x / ext4 rw 0 0\nbox:/ / nfs rw 0 0\n/dev/fuse / fuse.x rw 0 0\n/dev/y /nothing/here ext4 rw 0 0\n")
	if strings.Count(got, "\n") != 1 || !strings.HasPrefix(got, "/dev/x "+e+" ") {
		t.Errorf("%q", got)
	}
}
