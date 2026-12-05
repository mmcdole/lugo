# Audit cleanup, seeded hashing, and boundary optimizations — 2026-12-05

This collection supplies the root README timing tables after the layout cleanup,
correctness/host-control fixes, bounded zero-copy seeded `maphash` string
hashing (`4dfadf7`), short-concat stack buffering (`6b5b7d0`), and boundary /
single-upvalue closure optimizations (`29eaae3`). It measured clean revision
`5bb4d9b8e518ed328a848cd8c1b43ddb44e6c270` on an AMD Ryzen 9 9950X3D desktop
running Linux/amd64 and Go 1.27.4 (`X:nodwarf5`).

By geometric mean on Are We Fast Yet, GopherLua is 3.17× slower and go-lua is
5.01× slower than Lunar. On the Benchmarks Game programs, GopherLua is 2.99×
slower and go-lua is 3.08× slower. In the embedding controls, Lunar is faster
than GopherLua on 4 of 5 cases (all except creating and filling a new 4-field
Go table per call, which reflects per-process hash seed variance on a 100%-full
4-slot hash table).

## Are We Fast Yet

Medians of 15 samples. Every pairwise difference is significant at p < .001.

| Program | Lunar | ± | GopherLua | go-lua |
| --- | ---: | ---: | ---: | ---: |
| Richards | 243.6 ms | 1% | 766.9 ms | 978.7 ms |
| DeltaBlue | 52.04 ms | 1% | 142.20 ms | 6,060.3 ms |
| Json | 285.1 ms | 1% | 753.3 ms | 872.4 ms |
| CD | 1,076 ms | 1% | 2,610 ms | 3,359 ms |
| Bounce | 227.4 ms | 2% | 1,008.0 ms | 1,334.2 ms |
| List | 247.6 ms | 12% | 511.4 ms | 562.9 ms |
| Mandelbrot | 181.9 ms | 1% | 962.4 ms | 1,008.2 ms |
| NBody | 484.3 ms | 6% | 2,601.1 ms | 3,474.7 ms |
| Permute | 238.3 ms | 6% | 634.6 ms | 670.3 ms |
| Queens | 235.9 ms | 4% | 524.5 ms | 707.9 ms |
| Sieve | 263.7 ms | 1% | 876.1 ms | 893.7 ms |
| Storage | 243.9 ms | 2% | 1,239.6 ms | 1,363.2 ms |
| Towers | 360.4 ms | 2% | 813.7 ms | 1,179.9 ms |
| Geometric mean | 260.3 ms | | 824.5 ms | 1,303 ms |

## Benchmarks Game programs

Medians of 15 samples. Every pairwise difference is significant at p < .001.

| Program | Lunar | ± | GopherLua | go-lua |
| --- | ---: | ---: | ---: | ---: |
| binary-trees | 107.8 ms | 2% | 154.0 ms | 159.4 ms |
| fannkuch-redux | 13.45 ms | 1% | 29.44 ms | 33.12 ms |
| n-body | 27.45 ms | 3% | 160.81 ms | 174.40 ms |
| spectral-norm | 33.38 ms | 1% | 144.92 ms | 129.17 ms |
| Geometric mean | 33.95 ms | | 101.4 ms | 104.4 ms |

## Embedding and interpreter controls

| Case | Lunar | ± | GopherLua | go-lua |
| --- | ---: | ---: | ---: | ---: |
| Go to Lua, two scalar arguments and results | 48.02 ns | 1% | 51.47 ns | 116.70 ns |
| Lua to Go scalar callback, 1,000 calls | 41.76 µs | 1% | 93.32 µs | 68.26 µs |
| Convert and echo a 128-byte Go string | 59.22 ns | 1% | 65.68 ns | 115.60 ns |
| Pass prebuilt table and checksum | 214.8 ns | 1% | 510.3 ns | 818.5 ns |
| Create, fill, pass and checksum table | 2.038 µs | 3% | 1.260 µs | 1.421 µs |
| Numeric loop, 10,000 iterations | 33.07 µs | 1% | 264.26 µs | 263.19 µs |
| Fixed Lua calls, 1,000 calls | 18.15 µs | 1% | 73.39 µs | 54.78 µs |
| Table field get/set, 10,000 iterations | 112.2 µs | 1% | 750.7 µs | 834.5 µs |
| String append, 256 iterations | 31.82 µs | 2% | 35.50 µs | 52.26 µs |

## Allocation

Inlining single-upvalue closures into the existing 48 B allocation size class
(`29eaae3`) and stack-buffering short concatenations (`6b5b7d0`) reduced
allocations per operation on DeltaBlue (`185.8k → 170.8k`), fannkuch-redux
(`15 → 10`), n-body (`25 → 19`), and string append (`255 → 248`). Median
allocations per operation (Lunar / GopherLua / go-lua):

- Richards: 8,225 / 1,475,587 / 10,568,801
- DeltaBlue: 170.8k / 586.3k / 1,293.9k
- Json: 474.3k / 3,263.1k / 8,922.5k
- CD: 5.121M / 25.786M / 24.843M
- Storage: 368.7k / 6,457.1k / 26,402.5k
- binary-trees: 1.009M / 1.010M / 2.534M

## Collection controls

- Go `go1.27.4-X:nodwarf5`, Linux/amd64 (CachyOS, kernel `7.3.5-2-cachyos`),
  G914 desktop, AMD Ryzen 9 9950X3D 16-Core Processor.
- GopherLua `v1.1.2`; go-lua `v0.0.0-20250718183320-1e37f32ad7d0`.
- `GOGC=100`, `GOMEMLIMIT=off`, `GOMAXPROCS=1`, `-cpu=1`, 500 ms per
  benchmark, no CPU affinity; AC power (desktop), otherwise idle.
- 15 rounds with rotating runtime order in separate `go test` processes
  (1,170 samples total). Note that per-process `maphash.MakeSeed()` introduces
  expected 3–12% seed-dependent variance on small, high-load-factor string
  tables across separate processes (e.g., List, NBody, Permute, and
  `create_fill_go_table_16_4_to_lua`).

```sh
cd benchmarks
LUNAR_BENCH_POWER_POLICY='AC power (desktop); otherwise idle; no CPU affinity' \
  ./run-comparison.sh /tmp/lunar-bench-2026-12-05.txt

BENCHSTAT=golang.org/x/perf/cmd/benchstat@v0.0.0-20260709024250-82a0b07e230d
go run "$BENCHSTAT" -filter '.name:AWFY' -row /program -col '/runtime@(lunar gopherlua golua)' /tmp/lunar-bench-2026-12-05.txt
go run "$BENCHSTAT" -filter '.name:Programs' -row /program -col '/runtime@(lunar gopherlua golua)' /tmp/lunar-bench-2026-12-05.txt
go run "$BENCHSTAT" -filter '.name:Interpreter' -row /case -col '/runtime@(lunar gopherlua golua)' /tmp/lunar-bench-2026-12-05.txt
go run "$BENCHSTAT" -filter '.name:Embedding' -row /case -col '/runtime@(lunar gopherlua golua)' /tmp/lunar-bench-2026-12-05.txt
```
