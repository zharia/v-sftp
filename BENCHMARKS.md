# Storage benchmark baseline

## Environment

Initial baseline captured from GitHub Actions run 12 on 2026-12-14:

- Runner: Ubuntu 26.04, Linux amd64
- CPU: AMD EPYC 7763
- Go: 1.24.4
- SQLite: modernc.org/sqlite v1.39.1
- Database mode: SQLite file on the runner filesystem or SQLite `:memory:`
- SQLite connection pool: one open connection for deterministic in-memory semantics

These are microbenchmark results from a hosted CI machine, not a capacity guarantee. Run the suite on the deployment host before making sizing or architecture decisions.

## Results

The following values are from the first passing benchmark run, before the in-memory filesystem backend was added. Times are per operation.

| Operation | Filesystem | SQLite disk | SQLite memory |
|---|---:|---:|---:|
| Write 4 KiB | 201.8 µs | 1.336 ms | 328.4 µs |
| Read 4 KiB | 7.15 µs | 125.7 µs | 87.2 µs |
| Write 1 MiB | 3.323 ms | 9.534 ms | 7.498 ms |
| Read 1 MiB | 49.5 µs | 3.777 ms | 3.442 ms |
| Stat (7-byte file) | 2.05 µs | 66.4 µs | 48.0 µs |
| List 100 files | 52.1 µs | 528.0 µs | 488.6 µs |

The separate filesystem durability comparison measured:

| Operation | Filesystem with `fsync` |
|---|---:|
| Write 4 KiB | 355.1 µs |
| Write 1 MiB | 2.478 ms |

The ordinary filesystem write benchmark mirrors the current server path: write and close, without an explicit `fsync`. SQLite transaction commits have their own journaling and synchronous behaviour. Compare SQLite writes with the `filesystem-sync` numbers when durability is the relevant comparison, not only with the Close-only filesystem baseline.

## Large-file metadata follow-up

A subsequent passing CI run added a stat benchmark against a 1 MiB file:

| Operation | Filesystem | SQLite disk | SQLite memory |
|---|---:|---:|---:|
| Stat (1 MiB file) | 1.65 µs | 985 µs | 937 µs |

The database variants allocated approximately 2.1 MiB per stat operation, while the filesystem path allocated 368 bytes. This is not an inherent cost of SQL metadata lookup: the current database implementation's `stat` path calls `get`, and `get` selects and materializes the complete BLOB even though stat only needs metadata. A metadata-only query should remove most of this penalty. The benchmark makes this optimisation measurable.

## In-memory filesystem comparison

The suite now includes `filesystem-memory`, implemented as a small map-backed Go filesystem. This is a pure Go in-process filesystem: file contents and directory entries reside in process memory, and operations use filesystem-style APIs rather than SQL. It exercises in-process filesystem operations over Go maps and byte slices, without syscalls or privileged mounts.

Do not conflate this with either SQLite `:memory:` or Linux `tmpfs`:

- `filesystem-memory` measures a map-backed in-process filesystem; it is not a kernel VFS or Linux tmpfs.
- `sqlite-memory` measures SQLite SQL and BLOB operations without a database file.
- `tmpfs` is a kernel filesystem mounted in RAM; it still incurs kernel VFS and syscall costs. It is not currently included because hosted CI generally cannot rely on mount privileges.

## Interpretation

- The host filesystem was fastest in the initial three-backend run, especially for reads and metadata operations. The new `filesystem-memory` backend must be measured in the updated CI run before drawing a ranking that includes it.
- SQLite in memory was materially faster than disk-backed SQLite for small writes, but only modestly faster for 1 MiB writes and reads. SQL execution, BLOB conversion/copying, and allocation costs remain even when the database file is absent.
- Database writes allocated about 27.5 KiB per 4 KiB operation and about 9.6 MiB per 1 MiB operation. Database reads allocated about 10 KiB and 2.1 MiB respectively. This is a significant memory-pressure difference from the filesystem path.
- The 1 MiB filesystem read result reflects a warm page-cache workload; it is not a cold-storage throughput measurement.
- The stat benchmark in this first baseline used a 7-byte file. The suite now also includes a 1 MiB stat case to expose the current implementation's payload-fetch cost during metadata lookup.
- Directory listing measured a directory containing 100 files. It does not yet characterize very large directories or concurrent clients.

These benchmarks exercise the storage layer directly. They exclude SSH encryption, SFTP packet handling, network latency, and client-side behaviour. They are serial benchmarks, not a concurrency or multi-client capacity test.

## Reproducing

Run on the target machine:

```sh
go test -run '^
```

Compare repeated samples with `benchstat`. Keep the OS, filesystem, storage device, SQLite settings, power profile, and cache conditions consistent between runs.
 -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5 > storage-bench.txt
```

Compare repeated samples with `benchstat`. Keep the OS, filesystem, storage device, SQLite settings, power profile, and cache conditions consistent between runs.
