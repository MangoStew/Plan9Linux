package main

import (
	"os"
	"os/exec"
	"testing"
)

// All of these tests once more, on our own bus.
func TestOnOurBus(t *testing.T) {
	if os.Getenv("P9_TEST_BUS") != "" {
		t.Skip()
	}
	c := exec.Command(os.Args[0], "-test.run=Tray|Media|Player|Notif|Portal|Sleep|Logind")
	c.Env = append(os.Environ(), "P9_TEST_BUS=own")
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
