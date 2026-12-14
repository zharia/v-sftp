# Storage benchmark baseline

## Method

The benchmark compares storage operations beneath the SFTP protocol. Setup, schema creation, and fixture population are excluded from timed sections.

Backends:

- `filesystem`: ordinary host filesystem.
- `tmpfs`: a real Linux kernel filesystem mounted as `tmpfs`, using a temporary directory under `/dev/shm`. This exercises pathname lookup, kernel VFS, syscalls, tmpfs page handling, and file metadata operations. It is not an in-process map or SQLite `:memory:`.
- `sqlite-disk`: SQLite database file on the runner filesystem.
- `sqlite-memory`: SQLite `:memory:` database with one open connection.
- `filesystem-sync`: host filesystem write with explicit `fsync`, retained as a separate durability comparison.

The tmpfs benchmark verifies that `/dev/shm` is listed as a `tmpfs` mount in `/proc/mounts`. It skips the tmpfs cases if that mount is unavailable; it never silently substitutes an in-process data structure.

Workloads include 4 KiB and 1 MiB reads/writes, stat of a small and a 1 MiB file, and listing a directory containing 100 files. The benchmark is serial and excludes SSH encryption, SFTP packet handling, network latency, and client behaviour.

## Latest results

GitHub Actions run [#46](https://github.com/zharia/v-sftp/actions/runs/49296876078), 2026-12-14:

- Runner: Ubuntu 26.04, Linux amd64
- CPU: AMD EPYC 9V74 80-Core Processor
- Go: 1.24.4
- SQLite: modernc.org/sqlite v1.39.1
- SQLite connection pool: one open connection
- CI: `go test ./...`, `go build ./...`, and the benchmark suite all passed.

Times are per operation. Hosted-runner timings are noisy and should not be treated as capacity guarantees.

| Operation | Host filesystem | Real tmpfs | SQLite disk | SQLite memory |
|---|---:|---:|---:|---:|
| Write 4 KiB | 149.1 µs | **13.7 µs** | 968.8 µs | 194.2 µs |
| Read 4 KiB | 9.14 µs | **9.00 µs** | 137.7 µs | 95.5 µs |
| Write 1 MiB | 2.45 ms | **590.4 µs** | 3.62 ms | 2.84 ms |
| Read 1 MiB | **58.6 µs** | 81.0 µs | 7.29 ms | 6.91 ms |
| Stat (7-byte file) | 2.37 µs | 2.37 µs | 46.5 µs | 31.4 µs |
| Stat (1 MiB file) | 2.49 µs | 2.41 µs | 72.4 µs | 51.5 µs |
| List 100 files | 49.8 µs | **34.0 µs** | 477.5 µs | 454.2 µs |

The separate host-filesystem durability comparison in the same run measured:

| Operation | Host filesystem with `fsync` |
|---|---:|
| Write 4 KiB | 287.2 µs |
| Write 1 MiB | 2.50 ms |

The ordinary filesystem write benchmark writes and closes without explicit `fsync`, matching the current server path. SQLite commits have their own journaling and synchronous behaviour. Compare SQLite commit durability with the `filesystem-sync` figures when durability is the relevant comparison.

## Interpretation

- The RAM filesystem comparison is now a genuine kernel-level tmpfs comparison. The tmpfs backend is about 10.9x faster than the host filesystem for 4 KiB writes and 4.1x faster for 1 MiB writes in this run. Small reads are effectively tied; the host filesystem was faster for the 1 MiB read. tmpfs is not automatically faster for every workload or payload size.
- SQLite `:memory:` remains substantially slower than tmpfs for writes and reads in this run. The difference includes SQL execution, database BLOB handling, and allocation costs, not storage-device latency.
- SQLite write allocations fell materially after the follow-up changes. Against the preceding tmpfs-enabled CI run, 4 KiB SQLite writes fell from about 17.5 KiB/op to 7.9 KiB/op; 1 MiB writes fell from about 4.16 MiB/op to 2.07 MiB/op. The same comparison reduced write allocations from 153 to 111 and from 160 to 117 respectively. These allocation counts are more stable evidence than single-run latency comparisons.
- SQLite reads still materialise the requested BLOB in memory. A 1 MiB read allocates about 2.10 MiB. The returned `bytes.Reader` does not make another payload-sized copy, but `database/sql` and the SQLite driver still materialise the BLOB.
- Metadata-only `stat` remains in place. A 1 MiB file stat now allocates about 1.3 KiB rather than loading the full BLOB.
- tmpfs is backed by RAM but still traverses the kernel VFS and performs filesystem syscalls. SQLite `:memory:` is an in-process database, not a filesystem.

## SQLite optimisations included in this run

- Reads combine the access-time update and BLOB retrieval in one `UPDATE ... RETURNING` statement, supported by both SQLite and PostgreSQL.
- Reads select only the directory flag and BLOB required by the read path; `bytes.Reader` references the returned slice without another payload-sized copy.
- Writes grow the staging buffer geometrically rather than repeatedly allocating zero-filled growth slices for each 32 KiB write chunk.
- Writer creation checks only the existing target's directory flag; it no longer loads an existing file's BLOB just to decide whether the target is a directory.
- Remove and rename existence/type checks use metadata-only queries rather than fetching payloads.
- `setstat` reads metadata without loading the BLOB. It fetches and rewrites the payload only when the requested regular-file size actually changes.
- `stat` queries metadata columns directly and never loads the BLOB.

## Benchmark semantics and limitations

- SQLite `:memory:` removes database-file I/O, but still executes SQL and performs BLOB conversion and allocation.
- A single SQLite connection is used to make `:memory:` semantics deterministic and avoid benchmarking connection-pool contention.
- Results are machine-, kernel-, filesystem-, SQLite-build-, and cache-state-specific. The CI run uses one-second samples and a shared hosted runner; use repeated local samples for serious performance decisions.

## Reproducing

Run on Linux with a mounted tmpfs at `/dev/shm`:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5 > storage-bench.txt
```

Compare repeated samples with `benchstat`. Keep OS/kernel, filesystem, storage device, SQLite settings, power profile, and cache conditions consistent between runs.
