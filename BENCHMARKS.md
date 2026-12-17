# Storage benchmarks

The current filesystem data plane is Couchbase Lite C. The Go benchmark suite measures the actual storage contract implementation; historical SQLite/PostgreSQL filesystem benchmark results are obsolete and have been retired with that implementation.

## Current Go benchmarks

Source: `storage_benchmark_test.go`.

The suite currently measures:

- Couchbase Lite staged write and atomic publication for 4 KiB and 1 MiB files.
- Full-file reads using a persistent reader.
- 16 KiB range reads from a 1 MiB file.
- Namespace operations: create/write, stat, rename and remove.

Run locally in an environment with the pinned Couchbase Lite C native library and CGo enabled:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5
```

The dedicated GitHub Actions workflow runs shorter repeated samples as regression signals. Record the commit, runner, Couchbase Lite version, benchmark parameters and complete output when comparing results. CI timings are not production throughput guarantees.

## Interpretation

- Write benchmarks include chunk creation, staged persistence and atomic publication.
- Read benchmarks use a stable open reader; they do not include reader-open cost on every iteration.
- Range-read benchmarks measure bounded reads from the middle of a file.
- Namespace benchmarks include the document transactions required for each operation.
- Allocation counts matter alongside elapsed time: sparse files should consume metadata proportional to populated chunks, not logical file size.
- The benchmark suite is not an end-to-end SFTP benchmark; it excludes SSH encryption, packet framing, network latency and client behaviour.

## OpenSSH comparison

The previous OpenSSH-versus-SQLite comparison workflow and its results were retired when SQL filesystem storage was removed. They included SQL schema, `root_path`, SQLite journal-mode and staging-table assumptions that no longer describe this project. A new OpenSSH comparison must provision the unified Couchbase Lite database, including account documents, before results can be published.

## lwext4 RAM block-device experiment

The optional `bench/lwext4-ramfs` harness measures upstream lwext4 operating on a RAM-backed block device. It is a C filesystem-engine experiment, not a v-sftp backend or a directly comparable Couchbase Lite benchmark. Keep its results separate from Go storage measurements.

## Benchmark policy

- Do not publish historical SQLite filesystem results as current v-sftp performance.
- Do not compare unlike operations or conflate storage API results with end-to-end SFTP throughput.
- Tune chunk size, staging behaviour and lock granularity only from reproducible measurements.
- Keep benchmarks separate from the fast correctness gate.
