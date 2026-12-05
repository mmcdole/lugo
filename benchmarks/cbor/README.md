# CBOR graph benchmark

This nested module compares Lunar with stock GopherLua v1.1.2 on the same
deterministic CBOR load and save workload. The graph stresses large string maps,
dense numeric lists, mixed numeric/string keys, repeated record layouts, table
iteration, file I/O, and recursive codec calls.

The graph is reported as a large-table memory workload. General interpreter and
embedding results come from the benchmark module above it. The Lunar worker uses
Lunar's owned public API, explicitly opens the standard libraries required by
the fixture, and runs the default execution path. The stock
worker is selected with the `gopherlua_reference` build tag and uses the pinned
dependency in `stock.mod`; both builds otherwise compile the same generator,
workload, validation, and reporting code.

The current retained-memory results are summarized in
[`2026-09-25 Ryzen 7 4800U`](../results/2026-09-25-linux-amd64-memory/), which
covers both the CBOR graph and the table-shape suite. Earlier Apple M3 Pro
collections remain in the [results index](../results/).

## Deterministic synthetic fixtures

`testdata/cbor.lua` is lua-cbor 1.0.0 with one documented patch. Its license and
source details are in `testdata/LICENSE.lua-cbor` and
`testdata/PROVENANCE.md`. `testdata/workload.lua` is project-owned.

The generator contains no captured user or application data. Names, IDs,
coordinates, descriptions, timestamps, and graph relationships are synthetic
values derived only from deterministic counters. Generated corpora are not
checked in: the small file is 8,011 bytes and the large file is 9,208,046
bytes.

From this directory, generate the public fixtures:

```sh
go run ./cmd/generate \
  -preset small -output /tmp/lunar-cbor-small.cbor

go run ./cmd/generate \
  -preset large -output /tmp/lunar-cbor-large.cbor
```

The expected structural checksums and byte sizes are (raw file SHA-256 varies
across processes because `lua-cbor` encodes maps in `pairs()` order under
per-process seeded string hashing):

| Preset | Bytes | Structural SHA-256 |
|---|---:|---|
| small | 8,011 | `7bfe6d54697c9c0954bacc2b141d373e2d87ff419ab5f868359db0e673bcadfd` |
| large | 9,208,046 | `dfced0fa169e1abb659ef54220f2395c7c3b5757c1b8ae129b3487c7a489eead` |

Verify the file hashes with:

```sh
shasum -a 256 \
  /tmp/lunar-cbor-small.cbor \
  /tmp/lunar-cbor-large.cbor
```

Worker output validates the structural digest after decoding.

Each preset also has an independently calculated structural expectation:

| Preset | Areas | Rooms | Exits | Tables | Entries |
|---|---:|---:|---:|---:|---:|
| small | 3 | 32 | 96 | 172 | 871 |
| large | 341 | 36,705 | 109,742 | 183,513 | 938,452 |

## Build and smoke-test both runtimes

Build one fresh-process worker for each implementation:

```sh
go build -trimpath \
  -o /tmp/lunar-cbor-lunar ./cmd/workload

go build -trimpath -tags gopherlua_reference -modfile=stock.mod \
  -o /tmp/lunar-cbor-gopherlua ./cmd/workload
```

Run the small fixture through both load and save paths:

```sh
/tmp/lunar-cbor-lunar \
  -preset small -mode load -measurement retained \
  -fixture testdata -data /tmp/lunar-cbor-small.cbor
/tmp/lunar-cbor-lunar \
  -preset small -mode save -measurement retained \
  -fixture testdata -data /tmp/lunar-cbor-small.cbor

/tmp/lunar-cbor-gopherlua \
  -preset small -mode load -measurement retained \
  -fixture testdata -data /tmp/lunar-cbor-small.cbor
/tmp/lunar-cbor-gopherlua \
  -preset small -mode save -measurement retained \
  -fixture testdata -data /tmp/lunar-cbor-small.cbor
```

Every invocation copies the shared input into a private writable directory.
After the measured operation, it validates the decoded graph counts, round-trips
the graph, compares a canonical structural SHA-256 digest, and verifies that the
original input file did not change. The result also records the input, codec,
workload, runtime, Go, platform, and VCS identities.

## Fresh-process paired sampling

Timing and allocation noise should be sampled with `cmd/run`. It starts a new
worker process for every sample, randomizes implementation order within each
round, stages immutable copies of both binaries, and writes paired JSONL
evidence:

```sh
go run ./cmd/run \
  -baseline /tmp/lunar-cbor-gopherlua \
  -candidate /tmp/lunar-cbor-lunar \
  -preset large -mode load -measurement timing \
  -fixture testdata -data /tmp/lunar-cbor-large.cbor \
  -runs 15 -warmups 2 -seed 1 \
  -baseline-output /tmp/cbor-gopherlua-load.jsonl \
  -candidate-output /tmp/cbor-lunar-load.jsonl

go run ./cmd/compare \
  -baseline /tmp/cbor-gopherlua-load.jsonl \
  -candidate /tmp/cbor-lunar-load.jsonl \
  -min-samples 15 -bootstrap 10000 -seed 1
```

Use the same commands with `-mode save` and separate output files for save
measurements. Setup for save loads the graph before the measured interval.

The comparator reports medians, MAD, p95, mean, coefficient of variation,
bootstrap timing intervals, allocation ratios, and malloc ratios. Its numeric
gates are disabled by default, so the command above is descriptive. Optional
gates include `-max-cv`, `-max-elapsed-ratio`,
`-max-total-alloc-ratio`, and `-max-malloc-ratio`. Enabling any gate switches
the comparison to strict qualification: use at least 15 timing samples, pin the
baseline binary SHA-256 and VCS revision in both collection and comparison,
require a clean build with `-require-clean`, and write an exclusive report with
`-output`.

## Retained-memory measurements

Collect retained-memory results through the same randomized paired fresh-process
runner:

```sh
go run ./cmd/run \
  -baseline /tmp/lunar-cbor-gopherlua \
  -candidate /tmp/lunar-cbor-lunar \
  -preset large -mode load -measurement retained \
  -fixture testdata -data /tmp/lunar-cbor-large.cbor \
  -runs 15 -warmups 2 -seed 1 \
  -baseline-output /tmp/cbor-gopherlua-retained.jsonl \
  -candidate-output /tmp/cbor-lunar-retained.jsonl

go run ./cmd/compare \
  -baseline /tmp/cbor-gopherlua-retained.jsonl \
  -candidate /tmp/cbor-lunar-retained.jsonl \
  -min-samples 15 -bootstrap 10000 -seed 1
```

The memory fields have distinct meanings. Heap and allocation fields are
bytes, `mallocs_delta` is a count, and JSON elapsed values are nanoseconds:

- `heap_before` is absolute live Go heap after setup and two forced garbage
  collections, immediately before the operation.
- `heap_retained` is absolute live Go heap after the operation and two forced
  garbage collections.
- `heap_delta` is signed `heap_retained - heap_before`; it is the
  baseline-subtracted retained change, not an absolute footprint.
- `total_alloc_delta` and `mallocs_delta` are cumulative allocation changes
  across only the measured operation.

For load, the pre-operation baseline includes the initialized runtime and loaded
fixture code, while the retained heap additionally contains the decoded graph.
For save, setup preloads the graph before `heap_before`, so `heap_delta`
describes what encoding and writing retain beyond that graph. Report
`heap_retained` and `heap_delta` separately; neither should be substituted for
the other.

For a one-process smoke check, invoke either worker directly with
`-measurement retained -format jsonl`. Do not use that single result as a
published comparison.

## Controlled table-shape suite

The CBOR graph is a real-world composite. The shape suite in `cmd/shapes`
decomposes its retained-memory result into single-variable cases: table
count, key reuse, the 64-byte string-reuse limit, and raw key payload. Each
worker process builds one shape through the same two-engine bridge, anchors
it in a Lua global, and reports `heap_before`, `heap_retained`, and
`heap_delta` under the same double-collection stabilization as the CBOR
worker.

Shape construction rules keep every difference attributable to the runtime:

- tables are created without capacity hints, matching a dynamic decoder;
- values are boolean `true`, keeping boxed-number allocation out of scope;
- repeated keys are freshly cloned before every insertion, so retained
  sharing can come only from the runtime; and
- unique keys derive from chained SHA-256 blocks, so distinguishing bytes
  span the whole key rather than a counter suffix.

Every process self-verifies its built shape — table count, entry count, and
total key bytes — after the measured samples are captured.

Collect a published result set with the round-alternating fresh-process
script, which builds both workers and reports per-case medians:

```sh
scripts/shapes.sh /tmp/shape-results
```

List the cases or take a one-process smoke sample directly:

```sh
go run ./cmd/shapes -list
go run ./cmd/shapes -case one-unique-16 -format jsonl
```

Published shape results follow the same summary policy as CBOR: report the
revisions, measurement conditions, sample counts, medians and uncertainty in
one dated README. Keep JSONL records and other run output locally during
validation and review. The current summary is
[`2026-09-25 Ryzen 7 4800U`](../results/2026-09-25-linux-amd64-memory/).
Recollect the suite whenever table storage, string interning, or the
allocator changes, and publish a new dated summary without replacing previous
measurements.

## Native timing references

The optional [native runner](cmd/native/README.md) measures the same CBOR
workload in separately provisioned PUC Lua 5.1.5 and LuaJIT 2.1 processes.
Those results are timing references only; their allocator measurements are not
combined with Go heap metrics.

## Verification

Run both module variants:

```sh
go test ./...
go vet ./...

go test -tags gopherlua_reference -modfile=stock.mod ./...
go vet -tags gopherlua_reference -modfile=stock.mod ./...
```
