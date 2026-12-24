package main

import (
	"runtime"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// TestForget: vendor's gopher-lua is changed to forget the keys that a table
// has no more. If this fails, "go mod vendor" undid that: see doc/HACKING.org.
func TestForget(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	run := func(s string) {
		t.Helper()
		if err := L.DoString(s); err != nil {
			t.Fatal(err)
		}
	}
	run(`t, big, n = { keep = 1 }, ("x"):rep(100000), 0
	function churn(k)
		for i = 1, k do
			n = n + 1
			local s = n .. big
			t[s:sub(1, 20)], t[{}] = 1, 1
			for k in pairs(t) do if k ~= "keep" then t[k] = nil end end
		end
	end
	churn(100)`)
	was := heap()
	run(`churn(1000)`)
	if now := heap(); now > was+20e6 { // each key had 100 kB with it
		t.Errorf("%d MB more after 1000 keys came and went", (now-was)/1e6)
	}
	run(`assert(t.keep == 1 and next(t) == "keep" and next(t, "keep") == nil)
	-- order, and all of them, whatever was cleared
	local t, want = {}, {}
	for i = 1, 500 do t["k" .. i] = i end
	for i = 1, 500 do if i % 5 > 0 then t["k" .. i] = nil else want[#want + 1] = i end end
	for i = 501, 600 do t["k" .. i] = i; want[#want + 1] = i end
	local i = 0
	for k, v in pairs(t) do i = i + 1; assert(want[i] == v and k == "k" .. v) end
	assert(i == #want)
	-- a new key while it goes over them (ui.lua does it): none twice
	local seen, n = {}, 0
	for k in pairs(t) do
		assert(not seen[k]); seen[k] = true; n = n + 1
		if n <= 40 then t["new" .. n] = n; t["new" .. n] = nil end
	end
	assert(n == #want)`)
}
