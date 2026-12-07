package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMemoryUnits(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "meminfo"), []byte("MemTotal: 1024 kB\nMemAvailable: 0 kB\nMemFree: 10 kB\nHugePages_Total: 4\nHugepagesize: 2048 kB\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, e := sample(Config{ProcRoot: root, SysRoot: root})
	if e != nil {
		t.Fatal(e)
	}
	if s.Available != 0 || s.Used != 1048576 || s.HugeTotal != 4 || s.HugeSize != 2097152 {
		t.Fatalf("unexpected accounting: %+v", s)
	}
}
func TestDeltas(t *testing.T) {
	now := time.Now()
	cur := Sample{At: now, VM: map[string]uint64{"pgfault": 20, "pgmajfault": 4}}
	if len(deltas(cur, Sample{})) != 0 {
		t.Fatal("invalid baseline")
	}
	prev := Sample{At: now.Add(-time.Second), VM: map[string]uint64{"pgfault": 10}}
	d := deltas(cur, prev)
	if len(d) != 1 || d[0].Rate != 10 {
		t.Fatalf("unexpected rates: %+v", d)
	}
}
func TestPSICounter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "memory")
	if e := os.WriteFile(p, []byte("some avg10=1.00 avg60=2.00 avg300=3.00 total=9007199254740993\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if v := pressure(p); v.SomeTotal != 9007199254740993 || !v.Available {
		t.Fatalf("unexpected PSI: %+v", v)
	}
}
