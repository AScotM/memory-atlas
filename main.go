package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Config struct {
	Interval time.Duration
	History  int
	Width    int
	Plain    bool
	Once     bool
	JSON     bool
	NoColor  bool
	Top      int
	ProcRoot string
	Theme    string
}
type Pressure struct {
	Some10, Some60, Some300, Full10, Full60, Full300 float64
	SomeTotal, FullTotal                             uint64
	Available                                        bool
}
type VM struct {
	Values map[string]uint64
	At     time.Time
}
type Process struct {
	PID     int
	Name    string
	RSS     uint64
	Swap    uint64
	PSS     uint64
	Private uint64
	OOM     int
}
type Sample struct {
	At           time.Time         `json:"at"`
	Total        uint64            `json:"total_bytes"`
	Free         uint64            `json:"free_bytes"`
	Available    uint64            `json:"available_bytes"`
	Used         uint64            `json:"used_bytes"`
	Cache        uint64            `json:"cache_bytes"`
	Buffers      uint64            `json:"buffers_bytes"`
	Slab         uint64            `json:"slab_bytes"`
	SReclaimable uint64            `json:"slab_reclaimable_bytes"`
	SUnreclaim   uint64            `json:"slab_unreclaimable_bytes"`
	Anon         uint64            `json:"anonymous_bytes"`
	Mapped       uint64            `json:"mapped_bytes"`
	Shmem        uint64            `json:"shared_bytes"`
	Dirty        uint64            `json:"dirty_bytes"`
	Writeback    uint64            `json:"writeback_bytes"`
	SwapTotal    uint64            `json:"swap_total_bytes"`
	SwapFree     uint64            `json:"swap_free_bytes"`
	Commit       uint64            `json:"committed_bytes"`
	CommitLimit  uint64            `json:"commit_limit_bytes"`
	HugeTotal    uint64            `json:"huge_pages_total"`
	HugeFree     uint64            `json:"huge_pages_free"`
	HugeSize     uint64            `json:"huge_page_size_bytes"`
	Pressure     Pressure          `json:"pressure"`
	VM           map[string]uint64 `json:"vmstat"`
	Processes    []Process         `json:"processes,omitempty"`
	Warnings     []string          `json:"warnings,omitempty"`
}
type History struct {
	Used, Avail, Cache, Swap, PSI, Dirty []float64
	Limit                                int
}
type Delta struct {
	Key  string
	Rate float64
}
type Palette struct{ Blue, Green, Yellow, Red, Purple, Cyan, Dim, Bold, Reset string }

func rootPath(root string, parts ...string) string {
	p := []string{root}
	p = append(p, parts...)
	return filepath.Join(p...)
}
func readMap(path string, multiplier uint64) (map[string]uint64, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	m := map[string]uint64{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 1024*1024)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		k := strings.TrimSuffix(fields[0], ":")
		n, e := strconv.ParseUint(fields[1], 10, 64)
		if e == nil {
			if n > math.MaxUint64/multiplier {
				continue
			}
			m[k] = n * multiplier
		}
	}
	return m, sc.Err()
}
func pressure(path string) Pressure {
	p := Pressure{}
	f, e := os.Open(path)
	if e != nil {
		return p
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.Fields(sc.Text())
		if len(line) == 0 {
			continue
		}
		values := map[string]float64{}
		for _, x := range line[1:] {
			kv := strings.SplitN(x, "=", 2)
			if len(kv) == 2 {
				v, _ := strconv.ParseFloat(kv[1], 64)
				values[kv[0]] = v
			}
		}
		if line[0] == "some" {
			p.Some10 = values["avg10"]
			p.Some60 = values["avg60"]
			p.Some300 = values["avg300"]
			p.SomeTotal = uint64(values["total"])
			p.Available = true
		}
		if line[0] == "full" {
			p.Full10 = values["avg10"]
			p.Full60 = values["avg60"]
			p.Full300 = values["avg300"]
			p.FullTotal = uint64(values["total"])
		}
	}
	return p
}
func get(m map[string]uint64, k string) uint64 { return m[k] }
func sub(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return 0
}
func sum(a ...uint64) uint64 {
	var v uint64
	for _, n := range a {
		v += n
	}
	return v
}
func sample(cfg Config) (Sample, error) {
	m, e := readMap(rootPath(cfg.ProcRoot, "meminfo"), 1024)
	if e != nil {
		return Sample{}, e
	}
	v, _ := readMap(rootPath(cfg.ProcRoot, "vmstat"), 1)
	if v == nil {
		v = map[string]uint64{}
	}
	s := Sample{At: time.Now(), Total: get(m, "MemTotal"), Free: get(m, "MemFree"), Available: get(m, "MemAvailable"), Buffers: get(m, "Buffers"), Slab: get(m, "Slab"), SReclaimable: get(m, "SReclaimable"), SUnreclaim: get(m, "SUnreclaim"), Anon: get(m, "AnonPages"), Mapped: get(m, "Mapped"), Shmem: get(m, "Shmem"), Dirty: get(m, "Dirty"), Writeback: get(m, "Writeback"), SwapTotal: get(m, "SwapTotal"), SwapFree: get(m, "SwapFree"), Commit: get(m, "Committed_AS"), CommitLimit: get(m, "CommitLimit"), HugeTotal: get(m, "HugePages_Total"), HugeFree: get(m, "HugePages_Free"), HugeSize: get(m, "Hugepagesize"), Pressure: pressure(rootPath(cfg.ProcRoot, "pressure", "memory")), VM: v}
	s.Cache = sum(get(m, "Cached"), get(m, "SReclaimable"))
	s.Used = sub(s.Total, s.Available)
	if s.Total == 0 {
		return s, errors.New("MemTotal is zero or unavailable")
	}
	if s.Available == 0 {
		s.Available = sum(s.Free, s.Buffers, s.Cache)
		s.Used = sub(s.Total, s.Available)
		s.Warnings = append(s.Warnings, "MemAvailable unavailable; using approximation")
	}
	if cfg.Top > 0 {
		s.Processes = topProcesses(cfg.ProcRoot, cfg.Top)
	}
	if s.Pressure.Some10 >= 10 {
		s.Warnings = append(s.Warnings, "Elevated memory pressure")
	}
	if s.Pressure.Full10 >= 1 {
		s.Warnings = append(s.Warnings, "Full memory stalls detected")
	}
	if s.SwapTotal > 0 && float64(sub(s.SwapTotal, s.SwapFree))/float64(s.SwapTotal) > .85 {
		s.Warnings = append(s.Warnings, "Swap utilization above 85%")
	}
	if s.Available*100/s.Total < 10 {
		s.Warnings = append(s.Warnings, "Available RAM below 10%")
	}
	return s, nil
}
func topProcesses(root string, n int) []Process {
	entries, e := os.ReadDir(root)
	if e != nil {
		return nil
	}
	all := make([]Process, 0, 128)
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil || !entry.IsDir() {
			continue
		}
		data, e := readMap(rootPath(root, entry.Name(), "status"), 1024)
		if e != nil {
			continue
		}
		f, e := os.Open(rootPath(root, entry.Name(), "status"))
		if e != nil {
			continue
		}
		name := "?"
		oom := 0
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "Name:") {
				name = strings.TrimSpace(strings.TrimPrefix(line, "Name:"))
			}
		}
		f.Close()
		if b, e := os.ReadFile(rootPath(root, entry.Name(), "oom_score")); e == nil {
			oom, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		rss := data["VmRSS"]
		if rss == 0 {
			rss = data["RssAnon"] + data["RssFile"] + data["RssShmem"]
		}
		all = append(all, Process{PID: pid, Name: name, RSS: rss, Swap: data["VmSwap"], OOM: oom})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].RSS > all[j].RSS })
	if len(all) > n {
		all = all[:n]
	}
	return all
}
func (h *History) push(s Sample) {
	if h.Limit < 2 {
		h.Limit = 2
	}
	h.Used = appendTrim(h.Used, percent(s.Used, s.Total), h.Limit)
	h.Avail = appendTrim(h.Avail, percent(s.Available, s.Total), h.Limit)
	h.Cache = appendTrim(h.Cache, percent(s.Cache, s.Total), h.Limit)
	h.Swap = appendTrim(h.Swap, percent(sub(s.SwapTotal, s.SwapFree), s.SwapTotal), h.Limit)
	h.PSI = appendTrim(h.PSI, s.Pressure.Some10, h.Limit)
	h.Dirty = appendTrim(h.Dirty, percent(s.Dirty, s.Total), h.Limit)
}
func appendTrim(a []float64, v float64, max int) []float64 {
	a = append(a, v)
	if len(a) > max {
		return a[len(a)-max:]
	}
	return a
}
func percent(a, b uint64) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) * 100 / float64(b)
}
func bytes(n uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d %s", n, units[i])
	}
	return fmt.Sprintf("%.2f %s", v, units[i])
}
func palette(cfg Config) Palette {
	if cfg.NoColor || cfg.Plain || cfg.JSON {
		return Palette{}
	}
	p := Palette{Blue: "\x1b[38;5;75m", Green: "\x1b[38;5;84m", Yellow: "\x1b[38;5;220m", Red: "\x1b[38;5;203m", Purple: "\x1b[38;5;177m", Cyan: "\x1b[38;5;80m", Dim: "\x1b[2m", Bold: "\x1b[1m", Reset: "\x1b[0m"}
	if cfg.Theme == "mono" {
		p = Palette{Blue: "\x1b[37m", Green: "\x1b[37m", Yellow: "\x1b[37m", Red: "\x1b[1;37m", Purple: "\x1b[37m", Cyan: "\x1b[37m", Dim: "\x1b[2m", Bold: "\x1b[1m", Reset: "\x1b[0m"}
	}
	return p
}
func clamp(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
func bar(v float64, w int, on, off string) string {
	v = clamp(v)
	if w < 1 {
		return ""
	}
	filled := int(math.Round(v * float64(w) / 100))
	if filled > w {
		filled = w
	}
	return strings.Repeat(on, filled) + strings.Repeat(off, w-filled)
}
func spark(a []float64, w int) string {
	if len(a) == 0 {
		return ""
	}
	r := []rune("▁▂▃▄▅▆▇█")
	if w < 1 {
		w = 1
	}
	var b strings.Builder
	start := 0
	if len(a) > w {
		start = len(a) - w
	}
	for _, v := range a[start:] {
		i := int(math.Round(clamp(v) * 7 / 100))
		b.WriteRune(r[i])
	}
	return b.String()
}
func trend(a []float64) string {
	if len(a) < 2 {
		return "stable"
	}
	d := a[len(a)-1] - a[0]
	if d > 1 {
		return fmt.Sprintf("rising +%.1fpp", d)
	}
	if d < -1 {
		return fmt.Sprintf("falling %.1fpp", d)
	}
	return "stable"
}
func rate(current, prev uint64, elapsed float64) float64 {
	if elapsed <= 0 || current < prev {
		return 0
	}
	return float64(current-prev) / elapsed
}
func deltas(cur, prev Sample) []Delta {
	elapsed := cur.At.Sub(prev.At).Seconds()
	if elapsed <= 0 {
		return nil
	}
	keys := []string{"pgfault", "pgmajfault", "pswpin", "pswpout", "pgscan_kswapd", "pgscan_direct", "pgsteal_kswapd", "pgsteal_direct", "allocstall", "oom_kill", "compact_stall", "pgactivate", "pgdeactivate", "workingset_refault_file", "workingset_refault_anon"}
	out := make([]Delta, 0, len(keys))
	for _, k := range keys {
		if _, ok := cur.VM[k]; !ok {
			continue
		}
		out = append(out, Delta{Key: k, Rate: rate(cur.VM[k], prev.VM[k], elapsed)})
	}
	return out
}
func row(label string, v, total uint64, width int, color string, p Palette) string {
	pct := percent(v, total)
	return fmt.Sprintf("%-19s %s%s%s %6.1f%%  %12s", label, color, bar(pct, width, "█", "░"), p.Reset, pct, bytes(v))
}
func line(title string, width int, p Palette) string {
	return p.Bold + p.Cyan + "  " + title + p.Reset + " " + p.Dim + strings.Repeat("─", max(2, width-len(title)-4)) + p.Reset
}
func render(w io.Writer, s Sample, prev Sample, h History, cfg Config, frame int) {
	p := palette(cfg)
	width := cfg.Width
	if width < 36 {
		width = 36
	}
	if width > 140 {
		width = 140
	}
	bw := width - 36
	if bw < 16 {
		bw = 16
	}
	if !cfg.Plain && !cfg.Once {
		fmt.Fprint(w, "\x1b[H\x1b[2J")
	}
	fmt.Fprintf(w, "%s%s  MEMORY ATLAS%s  %s  frame %d  interval %s\n", p.Bold, p.Purple, p.Reset, s.At.Format("2006-01-02 15:04:05"), frame, cfg.Interval)
	fmt.Fprintf(w, "%s  Linux memory observatory  |  /proc/meminfo + vmstat + PSI%s\n\n", p.Dim, p.Reset)
	fmt.Fprintln(w, line("PHYSICAL MEMORY", width, p))
	fmt.Fprintln(w, row("Used (estimated)", s.Used, s.Total, bw, p.Red, p))
	fmt.Fprintln(w, row("Available", s.Available, s.Total, bw, p.Green, p))
	fmt.Fprintln(w, row("Free", s.Free, s.Total, bw, p.Blue, p))
	fmt.Fprintln(w, row("Page cache + reclaim", s.Cache, s.Total, bw, p.Cyan, p))
	fmt.Fprintln(w, row("Buffers", s.Buffers, s.Total, bw, p.Purple, p))
	fmt.Fprintf(w, "  Total: %-15s   Used trend: %-20s\n", bytes(s.Total), trend(h.Used))
	fmt.Fprintf(w, "  %sUsage history%s  %s\n\n", p.Dim, p.Reset, spark(h.Used, width-20))
	fmt.Fprintln(w, line("MEMORY LANDSCAPE", width, p))
	parts := []struct {
		name  string
		v     uint64
		color string
	}{{"Anonymous", s.Anon, p.Purple}, {"Mapped", s.Mapped, p.Blue}, {"Shared", s.Shmem, p.Cyan}, {"Slab", s.Slab, p.Yellow}, {"Slab reclaimable", s.SReclaimable, p.Green}, {"Slab unreclaim", s.SUnreclaim, p.Red}, {"Dirty", s.Dirty, p.Red}, {"Writeback", s.Writeback, p.Yellow}}
	for _, x := range parts {
		fmt.Fprintln(w, row(x.name, x.v, s.Total, bw, x.color, p))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, line("SWAP AND COMMIT", width, p))
	usedSwap := sub(s.SwapTotal, s.SwapFree)
	if s.SwapTotal > 0 {
		fmt.Fprintln(w, row("Swap used", usedSwap, s.SwapTotal, bw, p.Yellow, p))
		fmt.Fprintf(w, "  Swap total: %-14s  Swap history: %s\n", bytes(s.SwapTotal), spark(h.Swap, width-40))
	} else {
		fmt.Fprintln(w, "  Swap not configured")
	}
	if s.CommitLimit > 0 {
		fmt.Fprintln(w, row("Committed address", s.Commit, s.CommitLimit, bw, p.Purple, p))
		fmt.Fprintf(w, "  Commit limit: %s  (virtual commitment, not physical RAM usage)\n", bytes(s.CommitLimit))
	}
	if s.HugeTotal > 0 {
		fmt.Fprintf(w, "  Huge pages: %d total / %d free / %s each\n", s.HugeTotal, s.HugeFree, bytes(s.HugeSize))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, line("MEMORY PRESSURE", width, p))
	if s.Pressure.Available {
		fmt.Fprintf(w, "  Some stalls: 10s %6.2f%% | 60s %6.2f%% | 300s %6.2f%%\n", s.Pressure.Some10, s.Pressure.Some60, s.Pressure.Some300)
		fmt.Fprintf(w, "  Full stalls: 10s %6.2f%% | 60s %6.2f%% | 300s %6.2f%%\n", s.Pressure.Full10, s.Pressure.Full60, s.Pressure.Full300)
		fmt.Fprintf(w, "  PSI trend: %s\n", spark(h.PSI, width-20))
		if !prev.At.IsZero() {
			secs := s.At.Sub(prev.At).Seconds()
			fmt.Fprintf(w, "  Stall time rates: some %.2f ms/s  full %.2f ms/s\n", rate(s.Pressure.SomeTotal, prev.Pressure.SomeTotal, secs)/1000, rate(s.Pressure.FullTotal, prev.Pressure.FullTotal, secs)/1000)
		}
	} else {
		fmt.Fprintln(w, "  PSI memory data unavailable")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, line("KERNEL MEMORY EVENTS / SECOND", width, p))
	ds := deltas(s, prev)
	if len(ds) == 0 {
		fmt.Fprintln(w, "  Collecting baseline...")
	} else {
		for i := 0; i < len(ds); i += 3 {
			for j := i; j < i+3 && j < len(ds); j++ {
				fmt.Fprintf(w, "  %-25s %9.2f", ds[j].Key, ds[j].Rate)
			}
			fmt.Fprintln(w)
		}
	}
	fmt.Fprintln(w)
	if cfg.Top > 0 {
		fmt.Fprintln(w, line("TOP RESIDENT PROCESSES", width, p))
		fmt.Fprintf(w, "  %-7s %-25s %12s %12s %7s\n", "PID", "NAME", "RSS", "SWAP", "OOM")
		for _, x := range s.Processes {
			n := []rune(x.Name)
			if len(n) > 25 {
				n = n[:25]
			}
			fmt.Fprintf(w, "  %-7d %-25s %12s %12s %7d\n", x.PID, string(n), bytes(x.RSS), bytes(x.Swap), x.OOM)
		}
		fmt.Fprintln(w, "  Process RSS is not additive: shared pages may be counted multiple times.")
		fmt.Fprintln(w)
	}
	if len(s.Warnings) > 0 {
		fmt.Fprintln(w, line("OBSERVATIONS", width, p))
		for _, x := range s.Warnings {
			fmt.Fprintf(w, "  %s!%s %s\n", p.Yellow, p.Reset, x)
		}
	}
	fmt.Fprintf(w, "\n%s  Ctrl+C to exit | --once for a snapshot | --json for structured output%s\n", p.Dim, p.Reset)
}
func snapshot(w io.Writer, s Sample, cfg Config) error {
	if cfg.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(s)
	}
	h := History{Limit: cfg.History}
	h.push(s)
	render(w, s, Sample{}, h, cfg, 1)
	return nil
}
func main() {
	var cfg Config
	var ms int
	flag.IntVar(&ms, "interval", 1000, "sampling interval in milliseconds")
	flag.IntVar(&cfg.History, "history", 90, "samples retained for trends")
	flag.IntVar(&cfg.Width, "width", 90, "display width")
	flag.BoolVar(&cfg.Plain, "plain", false, "disable screen clearing and ANSI colors")
	flag.BoolVar(&cfg.Once, "once", false, "capture one snapshot and exit")
	flag.BoolVar(&cfg.JSON, "json", false, "output JSON snapshots, one per sample")
	flag.BoolVar(&cfg.NoColor, "no-color", false, "disable ANSI colors")
	flag.IntVar(&cfg.Top, "top", 8, "number of processes to display; zero disables process scanning")
	flag.StringVar(&cfg.ProcRoot, "proc", "/proc", "procfs mount point")
	flag.StringVar(&cfg.Theme, "theme", "aurora", "color theme: aurora or mono")
	flag.Parse()
	if ms < 100 {
		fmt.Fprintln(os.Stderr, "interval must be at least 100 milliseconds")
		os.Exit(2)
	}
	if cfg.History < 2 {
		cfg.History = 2
	}
	if cfg.History > 10000 {
		cfg.History = 10000
	}
	if cfg.Top < 0 || cfg.Top > 100 {
		fmt.Fprintln(os.Stderr, "top must be between 0 and 100")
		os.Exit(2)
	}
	if cfg.Width < 36 {
		cfg.Width = 36
	}
	cfg.Interval = time.Duration(ms) * time.Millisecond
	if cfg.JSON {
		cfg.Plain = true
	}
	s, e := sample(cfg)
	if e != nil {
		fmt.Fprintln(os.Stderr, "memory-atlas:", e)
		os.Exit(1)
	}
	if cfg.Once {
		if e := snapshot(os.Stdout, s, cfg); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	if !cfg.Plain {
		fmt.Print("\x1b[?25l")
		defer fmt.Print("\x1b[?25h\x1b[0m\n")
	}
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	h := History{Limit: cfg.History}
	h.push(s)
	var prev Sample
	frame := 1
	for {
		if cfg.JSON {
			b, e := json.Marshal(s)
			if e == nil {
				fmt.Println(string(b))
			}
		} else {
			render(os.Stdout, s, prev, h, cfg, frame)
		}
		select {
		case <-sig:
			return
		case <-ticker.C:
			prev = s
			s, e = sample(cfg)
			if e != nil {
				fmt.Fprintln(os.Stderr, "memory-atlas:", e)
				return
			}
			h.push(s)
			frame++
		}
	}
}
