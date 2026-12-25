# Measuring the daemon's memory

The daemon with a fake driver, and pprof. It is not part of orbs: only `-tags measure` builds it.

    measure/run.sh 6 idle            # 0, 6 or 40 orbs; idle, ui or logs; 120 seconds
    measure/run.sh 6 ui 300

It prints one JSON line: resident (`rss_kb`), private and anonymous memory, the heap in use
against what Go holds (`heap_sys_kb`, `heap_released_kb`), goroutines, collections, CPU seconds, and
the programs the daemon started (`children_*`). On the Mac, where /proc has nothing, look at the
daemon itself while it runs normally: `footprint $(pgrep -f 'orbs system serve')` and `ps -o rss,time -p PID`.

For the heap in detail, start `go build -tags measure -o /tmp/m ./measure`, and
`MEASURE_PORT_FILE=/tmp/port /tmp/m -orbs 6`, then `go tool pprof -sample_index=alloc_space -top /tmp/m http://$(cat /tmp/port)/debug/pprof/allocs`.
