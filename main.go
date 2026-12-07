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
	"unicode"
	"unsafe"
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
	SysRoot  string
	PSS      bool
	Cgroup   string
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
	PID          int
	Name         string
	RSS          uint64
	Swap         uint64
	PSS          uint64
	Private      uint64
	OOM          int
	PSSAvailable bool
}
type Sample struct {
	Nodes        []Node            `json:"numa,omitempty"`
	Buddy        []Buddy           `json:"buddy,omitempty"`
	Groups       map[string]uint64 `json:"cgroup,omitempty"`
	Extra        map[string]uint64 `json:"memory_details,omitempty"`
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
			scale := multiplier
			if multiplier == 1024 && (len(fields) < 3 || fields[2] != "kB") {
				scale = 1
			}
			if n > math.MaxUint64/scale {
				continue
			}
			m[k] = n * scale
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
		var total uint64
		for _, x := range line[1:] {
			kv := strings.SplitN(x, "=", 2)
			if len(kv) == 2 {
				if kv[0] == "total" {
					total, _ = strconv.ParseUint(kv[1], 10, 64)
					continue
				}
				v, err := strconv.ParseFloat(kv[1], 64)
				if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
					continue
				}
				values[kv[0]] = v
			}
		}
		if line[0] == "some" {
			p.Some10 = values["avg10"]
			p.Some60 = values["avg60"]
			p.Some300 = values["avg300"]
			p.SomeTotal = total
			p.Available = true
		}
		if line[0] == "full" {
			p.Full10 = values["avg10"]
			p.Full60 = values["avg60"]
			p.Full300 = values["avg300"]
			p.FullTotal = total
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
	if _, exists := m["MemAvailable"]; !exists {
		s.Available = sum(s.Free, s.Buffers, s.Cache)
		s.Used = sub(s.Total, s.Available)
		s.Warnings = append(s.Warnings, "MemAvailable unavailable; using approximation")
	}
	if cfg.Top > 0 {
		s.Processes = topProcesses(cfg.ProcRoot, cfg.Top, cfg.PSS)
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
	if percent(s.Available, s.Total) < 10 {
		s.Warnings = append(s.Warnings, "Available RAM below 10%")
	}
	s.Extra = make(map[string]uint64)
	for _, k := range []string{"Active(anon)", "Inactive(anon)", "Active(file)", "Inactive(file)", "Unevictable", "Mlocked", "KernelStack", "PageTables", "SecPageTables", "Percpu", "AnonHugePages", "ShmemHugePages", "FileHugePages", "HugePages_Rsvd", "HugePages_Surp", "Hugetlb", "SwapCached", "Zswap", "Zswapped"} {
		if v, ok := m[k]; ok {
			s.Extra[k] = v
		}
	}
	s.Nodes = readNodes(cfg.SysRoot)
	s.Buddy = readBuddy(rootPath(cfg.ProcRoot, "buddyinfo"))
	if cfg.Cgroup != "" {
		s.Groups = readGroup(cfg.Cgroup)
	}
	return s, nil
}
func topProcesses(root string, n int, pss bool) []Process {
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
		f, e := os.Open(rootPath(root, entry.Name(), "status"))
		if e != nil {
			continue
		}
		data := map[string]uint64{}
		name := "?"
		oom := 0
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 2 {
				continue
			}
			key := strings.TrimSuffix(fields[0], ":")
			if key == "Name" {
				name = safeName(strings.TrimSpace(strings.TrimPrefix(sc.Text(), "Name:")))
				continue
			}
			if len(fields) >= 3 && fields[2] == "kB" {
				if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil && v <= math.MaxUint64/1024 {
					data[key] = v * 1024
				}
			}
		}
		f.Close()
		if sc.Err() != nil {
			continue
		}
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
	if pss {
		for i := range all {
			m, e := readMap(rootPath(root, strconv.Itoa(all[i].PID), "smaps_rollup"), 1024)
			if e == nil {
				if v, ok := m["Pss"]; ok {
					all[i].PSS = v
					all[i].PSSAvailable = true
					all[i].Private = sum(m["Private_Clean"], m["Private_Dirty"], m["Private_Hugetlb"])
				}
			}
		}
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
	if cfg.Theme == "moon" {
		p = Palette{Blue: "\x1b[38;2;122;155;211m", Green: "\x1b[38;2;155;210;193m", Yellow: "\x1b[38;2;235;199;142m", Red: "\x1b[38;2;237;145;155m", Purple: "\x1b[38;2;183;167;231m", Cyan: "\x1b[38;2;174;215;235m", Dim: "\x1b[38;2;130;143;166m", Bold: "\x1b[1m", Reset: "\x1b[0m"}
	}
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
	if prev.At.IsZero() || elapsed <= 0 {
		return nil
	}
	keys := []string{"pgfault", "pgmajfault", "pswpin", "pswpout", "pgscan_kswapd", "pgscan_direct", "pgsteal_kswapd", "pgsteal_direct", "allocstall", "oom_kill", "compact_stall", "pgactivate", "pgdeactivate", "workingset_refault_file", "workingset_refault_anon"}
	out := make([]Delta, 0, len(keys))
	for _, k := range keys {
		if _, ok := cur.VM[k]; !ok {
			continue
		}
		if old, ok := prev.VM[k]; ok && cur.VM[k] >= old {
			out = append(out, Delta{Key: k, Rate: rate(cur.VM[k], old, elapsed)})
		}
	}
	return out
}
func row(label string, v, total uint64, width int, color string, p Palette) string {
	pct := percent(v, total)
	return fmt.Sprintf("%-21s %s%s%s %6.1f%%  %12s", label, color, bar(pct, width, "━", "─"), p.Reset, pct, bytes(v))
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
	bw := width - 43
	if bw < 8 {
		bw = 8
	}
	if !cfg.Plain && !cfg.Once {
		fmt.Fprint(w, "\x1b[H\x1b[2J")
	}
	fmt.Fprintf(w, "%s%s  M E M O R Y   A T L A S  /  LUNAR%s  %s  frame %d  interval %s\n", p.Bold, p.Purple, p.Reset, s.At.Format("2006-01-02 15:04:05"), frame, cfg.Interval)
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
		if !prev.At.IsZero() && prev.Pressure.Available {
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
		cols := max(1, width/38)
		for i := 0; i < len(ds); i += cols {
			for j := i; j < i+cols && j < len(ds); j++ {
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
	renderDetails(w, s, cfg, p, width)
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
	flag.IntVar(&cfg.Width, "width", 0, "display width")
	flag.BoolVar(&cfg.Plain, "plain", false, "disable screen clearing and ANSI colors")
	flag.BoolVar(&cfg.Once, "once", false, "capture one snapshot and exit")
	flag.BoolVar(&cfg.JSON, "json", false, "output JSON snapshots, one per sample")
	flag.BoolVar(&cfg.NoColor, "no-color", false, "disable ANSI colors")
	flag.IntVar(&cfg.Top, "top", 8, "number of processes to display; zero disables process scanning")
	flag.StringVar(&cfg.ProcRoot, "proc", "/proc", "procfs mount point")
	flag.StringVar(&cfg.Theme, "theme", "moon", "color theme: moon, aurora or mono")
	flag.StringVar(&cfg.SysRoot, "sys", "/sys", "sysfs root")
	flag.StringVar(&cfg.Cgroup, "cgroup", "", "cgroup v2 directory to inspect")
	flag.BoolVar(&cfg.PSS, "pss", false, "read smaps_rollup for top RSS processes")
	flag.Parse()
	if cfg.Width == 0 {
		cfg.Width = terminalWidth()
	}
	if cfg.Theme != "moon" && cfg.Theme != "aurora" && cfg.Theme != "mono" {
		fmt.Fprintln(os.Stderr, "unknown theme")
		os.Exit(2)
	}
	if !isTerminal() {
		cfg.Plain = true
	}
	if os.Getenv("NO_COLOR") != "" {
		cfg.NoColor = true
	}
	if ms < 100 || ms > 3600000 {
		fmt.Fprintln(os.Stderr, "interval must be between 100 and 3600000 milliseconds")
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
	if cfg.Width < 60 {
		cfg.Width = 60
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

type Node struct {
	ID    string `json:"id"`
	Total uint64 `json:"total_bytes"`
	Free  uint64 `json:"free_bytes"`
}
type Buddy struct {
	Node   int      `json:"node"`
	Zone   string   `json:"zone"`
	Orders []uint64 `json:"free_blocks_by_order"`
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return '?'
		}
		return r
	}, s)
}
func terminalWidth() int {
	var ws struct{ Rows, Cols, X, Y uint16 }
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, os.Stdout.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if e == 0 && ws.Cols > 0 {
		return int(ws.Cols)
	}
	return 90
}
func isTerminal() bool {
	var ws struct{ Rows, Cols, X, Y uint16 }
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, os.Stdout.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	return e == 0
}
func readNodes(root string) []Node {
	paths, _ := filepath.Glob(filepath.Join(root, "devices/system/node/node[0-9]*", "meminfo"))
	var out []Node
	for _, path := range paths {
		b, e := os.ReadFile(path)
		if e != nil {
			continue
		}
		n := Node{ID: filepath.Base(filepath.Dir(path))}
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 5 {
				continue
			}
			v, e := strconv.ParseUint(f[3], 10, 64)
			if e != nil || v > math.MaxUint64/1024 {
				continue
			}
			switch f[2] {
			case "MemTotal:":
				n.Total = v * 1024
			case "MemFree:":
				n.Free = v * 1024
			}
		}
		if n.Total > 0 {
			out = append(out, n)
		}
	}
	return out
}
func readBuddy(path string) []Buddy {
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	defer f.Close()
	var out []Buddy
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		v := strings.Fields(sc.Text())
		if len(v) < 5 || v[0] != "Node" || v[2] != "zone" {
			continue
		}
		id, e := strconv.Atoi(strings.TrimSuffix(v[1], ","))
		if e != nil {
			continue
		}
		b := Buddy{Node: id, Zone: safeName(v[3])}
		for _, x := range v[4:] {
			n, e := strconv.ParseUint(x, 10, 64)
			if e != nil {
				break
			}
			b.Orders = append(b.Orders, n)
		}
		if len(b.Orders) == len(v)-4 {
			out = append(out, b)
		}
	}
	return out
}
func readGroup(path string) map[string]uint64 {
	m := map[string]uint64{}
	for _, k := range []string{"memory.current", "memory.peak", "memory.max", "memory.high", "memory.swap.current", "memory.swap.max"} {
		b, e := os.ReadFile(filepath.Join(path, k))
		if e == nil {
			if n, e := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); e == nil {
				m[k] = n
			}
		}
	}
	for _, k := range []string{"memory.events", "memory.stat"} {
		v, e := readMap(filepath.Join(path, k), 1)
		if e == nil {
			for key, n := range v {
				m[k+"."+key] = n
			}
		}
	}
	return m
}
func renderDetails(w io.Writer, s Sample, cfg Config, p Palette, width int) {
	fmt.Fprintln(w, line("KERNEL MEMORY DETAIL", width, p))
	keys := make([]string, 0, len(s.Extra))
	for k := range s.Extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		v := bytes(s.Extra[k])
		if strings.HasPrefix(k, "HugePages_") {
			v = strconv.FormatUint(s.Extra[k], 10)
		}
		fmt.Fprintf(w, "  %-24s %14s", k, v)
		if (i+1)%max(1, width/42) == 0 || i == len(keys)-1 {
			fmt.Fprintln(w)
		}
	}
	if len(s.Nodes) > 0 {
		fmt.Fprintln(w, line("NUMA / FREE MEMORY", width, p))
		for _, n := range s.Nodes {
			fmt.Fprintln(w, row(n.ID, n.Free, n.Total, max(8, width-43), p.Blue, p))
		}
	}
	if len(s.Buddy) > 0 {
		fmt.Fprintln(w, line("BUDDY ALLOCATOR / FREE BLOCKS", width, p))
		for _, b := range s.Buddy {
			fmt.Fprintf(w, "  Node %d / %s\n  ", b.Node, b.Zone)
			for i, n := range b.Orders {
				if i > 0 && i%max(1, width/13) == 0 {
					fmt.Fprint(w, "\n  ")
				}
				fmt.Fprintf(w, "%s%02d%s:%-9d", p.Dim, i, p.Reset, n)
			}
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, "  Orders represent blocks of 2^order base pages, not bytes.")
	}
	if cfg.PSS {
		fmt.Fprintln(w, line("PROCESS PROPORTIONAL MEMORY", width, p))
		for _, x := range s.Processes {
			if x.PSSAvailable {
				fmt.Fprintf(w, "  %7d  PSS %12s  Private %12s\n", x.PID, bytes(x.PSS), bytes(x.Private))
			} else {
				fmt.Fprintf(w, "  %7d  unavailable\n", x.PID)
			}
		}
	}
	if cfg.Cgroup != "" {
		fmt.Fprintln(w, line("CGROUP V2", width, p))
		for _, k := range []string{"memory.current", "memory.peak", "memory.max", "memory.high", "memory.swap.current", "memory.events.oom", "memory.events.oom_kill", "memory.events.high"} {
			if v, ok := s.Groups[k]; ok {
				value := bytes(v)
				if strings.HasPrefix(k, "memory.events.") {
					value = strconv.FormatUint(v, 10)
				}
				fmt.Fprintf(w, "  %-25s %14s\n", k, value)
			} else {
				fmt.Fprintf(w, "  %-25s %14s\n", k, "unavailable/max")
			}
		}
	}
	fmt.Fprintln(w, "  Memory categories overlap; do not sum them.")
}
