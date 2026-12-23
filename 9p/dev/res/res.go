// Package res is what this machine has and how busy it is, for other
// machines to read: rcpu -h any chooses by it. All sizes are in bytes.
//
//	sysname   the machine's name
//	cpu       "cores N", then "load 1min 5min 15min"
//	mem       "total N", "free N" (what programs could still get), then
//	          "swap TOTAL FREE"
//	gpu       a line each: name driver busy% memory-used memory-total, with
//	          - for what the driver doesn't tell (most but amdgpu don't)
//	disk      a line for each mounted disk: device directory total free;
//	          spaces in names are \040, as in /proc/mounts
//
// Lines and words may be added at the end: skip those you don't know.
package res

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"plan9linux/9p/srv9p"
)

func New() srv9p.Node {
	file := func(name string, get func() (string, error)) srv9p.Node {
		return &srv9p.TextFile{Name: name, Perm: 0444, Get: get}
	}
	return srv9p.NewDir("res", 0555,
		file("sysname", os.Hostname),
		file("cpu", cpu),
		file("mem", func() (string, error) {
			b, err := os.ReadFile("/proc/meminfo")
			if err != nil {
				return "", err
			}
			return mem(string(b)), nil
		}),
		file("gpu", func() (string, error) { return gpu("/sys/class/drm"), nil }),
		file("disk", func() (string, error) {
			b, err := os.ReadFile("/proc/self/mounts")
			if err != nil {
				return "", err
			}
			return disk(string(b)), nil
		}))
}

func cpu() (string, error) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return "", errors.New("bad /proc/loadavg")
	}
	// NumCPU: those p9d may use, and so what it runs
	return fmt.Sprintf("cores %d\nload %s\n", runtime.NumCPU(), strings.Join(f[:3], " ")), nil
}

// ParseCPU reads the cpu file, another machine's too, so it is checked.
func ParseCPU(s string) (cores int, load float64, err error) {
	load = -1
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "cores":
			cores, _ = strconv.Atoi(f[1])
		case "load":
			if load, err = strconv.ParseFloat(f[1], 64); err != nil {
				load = -1
			}
		}
	}
	if cores < 1 || cores > 1<<20 || !(load >= 0 && load < 1e9) { // NaN fails too
		return 0, 0, errors.New("bad cpu file")
	}
	return cores, load, nil
}

func mem(meminfo string) string {
	v := map[string]uint64{}
	for _, l := range strings.Split(meminfo, "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			n, _ := strconv.ParseUint(f[1], 10, 64)
			v[f[0]] = n * 1024
		}
	}
	return fmt.Sprintf("total %d\nfree %d\nswap %d %d\n", v["MemTotal:"], v["MemAvailable:"], v["SwapTotal:"], v["SwapFree:"])
}

func gpu(sys string) string {
	cards, _ := filepath.Glob(filepath.Join(sys, "renderD*"))
	var b strings.Builder
	for _, c := range cards {
		dev := filepath.Join(c, "device")
		driver := "-"
		if l, err := os.Readlink(filepath.Join(dev, "driver")); err == nil {
			driver = filepath.Base(l)
		}
		num := func(name string) string {
			s, err := os.ReadFile(filepath.Join(dev, name))
			n, e := strconv.ParseUint(strings.TrimSpace(string(s)), 10, 64)
			if err != nil || e != nil {
				return "-"
			}
			return strconv.FormatUint(n, 10)
		}
		fmt.Fprintln(&b, filepath.Base(c), driver, num("gpu_busy_percent"), num("mem_info_vram_used"), num("mem_info_vram_total"))
	}
	return b.String()
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// disk leaves out what isn't on a disk here: asking a network file system
// may hang.
func disk(mounts string) string {
	seen := map[string]bool{}
	var b strings.Builder
	for _, l := range strings.Split(mounts, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || !strings.HasPrefix(f[0], "/dev/") || strings.HasPrefix(f[2], "fuse") || seen[f[0]] {
			continue
		}
		var st syscall.Statfs_t
		if syscall.Statfs(unescape.Replace(f[1]), &st) != nil {
			continue
		}
		seen[f[0]] = true
		fmt.Fprintln(&b, f[0], f[1], uint64(st.Blocks)*uint64(st.Bsize), uint64(st.Bavail)*uint64(st.Bsize))
	}
	return b.String()
}
