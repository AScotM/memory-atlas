# Memory Atlas 2.0 — Lunar Edition

A standard-library-only Linux memory observatory written in Go. Licensed under GPLv3.

## Build

Target: Go 1.27 on Linux. Also tested with Go 1.23.2.

```sh
go build -o memory-atlas main.go
go test main.go main_test.go
./memory-atlas
```

## Usage

```sh
./memory-atlas --once
./memory-atlas --theme moon --interval 2000 --top 8
./memory-atlas --once --pss --top 5
./memory-atlas --once --json
./memory-atlas --json --interval 5000 --top 0
./memory-atlas --once --cgroup /sys/fs/cgroup
./memory-atlas --plain --width 100
```

The default moon palette uses ANSI truecolor. Aurora and mono themes are available. Width is detected at startup; redirected output disables ANSI. Unicode rendering depends on the terminal font. `--once --json` emits a single JSON document; continuous JSON emits NDJSON. `--proc` and `--sys` override kernel filesystem roots for fixtures. `--history` controls retained samples.

## Accounting

Used RAM is total minus available. Missing MemAvailable is approximated; a real zero is preserved. Memory categories overlap and must not be summed. Huge page counts are unitless; sizes are bytes. PSI totals are microseconds and event rates use elapsed sample time with valid counter baselines. NUMA displays node free memory, not node availability. Buddy orders count free blocks of 2^order base pages, not bytes or a direct fragmentation percentage.

Optional PSS and private memory are read from smaps_rollup only for the top RSS processes; permission failures are expected and marked unavailable. Private memory includes private hugetlb where reported. Process RSS is not additive. Cgroup v2 inspection is opt-in; unlimited and unavailable scalar limits are not distinguished in this release. No elevated privileges are required for ordinary system statistics.

## Scope

The release retains the original dashboard and adds NUMA, buddy allocator, extended meminfo, optional PSS and cgroup v2 data. CSV, migration-type analysis and adaptive sampling are not implemented. Sampling scans process status files unless --top 0 is selected. Use a longer interval on busy systems.
