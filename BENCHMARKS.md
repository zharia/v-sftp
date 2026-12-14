# Storage benchmark baseline

## Method

The benchmark compares the storage operations beneath the SFTP protocol. Setup, schema creation, and fixture population are excluded from timed sections.

Backends:

- `filesystem`: host filesystem, write and close (no explicit `fsync`).
- `filesystem-memory`: dependency-free, map-backed Go filesystem. Data and directory entries are held in process memory; this is not a kernel VFS or Linux tmpfs.
- `sqlite-disk`: SQLite database file on the runner filesystem.
- `sqlite-memory`: SQLite `:memory:` database with one open connection.
- `filesystem-sync`: host filesystem write with an explicit `fsync`, included as a separate durability comparison.

Workloads include 4 KiB and 1 MiB reads/writes, stat of a small and a 1 MiB file, and listing a directory containing 100 files. The benchmark is serial and excludes SSH encryption, SFTP packet handling, network latency, and client behaviour.

## Current four-backend results

GitHub Actions run [#32](https://github.com/zharia/v-sftp/actions/runs/49294175098), 2026-12-14:

- Runner: Ubuntu 26.04, Linux amd64
- CPU: AMD EPYC 9V74 80-Core Processor
- Go: 1.24.4
- SQLite: modernc.org/sqlite v1.39.1
- SQLite connection pool: one open connection

Times are per operation. These are hosted-runner microbenchmarks, not capacity guarantees.

| Operation | Host filesystem | Memory filesystem | SQLite disk | SQLite memory |
|---|---:|---:|---:|---:|
| Write 4 KiB | 498.3 µs | **737.5 ns** | 1.739 ms | 202.9 µs |
| Read 4 KiB | 7.08 µs | **90.4 ns** | 78.4 µs | 47.3 µs |
| Write 1 MiB | 4.00 ms | **102.8 µs** | 28.66 ms | 6.22 ms |
| Read 1 MiB | 45.6 µs | **38.4 µs** | 2.99 ms | 2.57 ms |
| Stat (7-byte file) | 1.87 µs | **26.0 ns** | 38.4 µs | 26.8 µs |
| Stat (1 MiB file) | 1.91 µs | **32.8 ns** | 1.388 ms | 1.221 ms |
| List 100 files | 39.7 µs | **10.2 µs** | 374.7 µs | 355.8 µs |

The separate host-filesystem durability comparison in the same run measured:

| Operation | Host filesystem with `fsync` |
|---|---:|
| Write 4 KiB | 630.9 µs |
| Write 1 MiB | 6.40 ms |

The ordinary filesystem write benchmark mirrors the current server path: write and close, without an explicit `fsync`. SQLite commits have their own journaling and synchronous behaviour. Compare SQLite writes with the `filesystem-sync` figures when durability is the relevant comparison, not only with the close-only filesystem baseline.

## Interpretation

- The map-backed in-memory filesystem is fastest across every measured operation. It avoids syscalls, kernel VFS traversal, storage-device interaction, SQL execution, and database BLOB conversion. This is a lower-bound comparison for an in-process memory store, not a like-for-like durability comparison.
- Against the host filesystem, the memory filesystem is approximately 6.8x faster for 4 KiB writes, 78x for 4 KiB reads, 39x for 1 MiB writes, and 1.2x for 1 MiB reads. The smaller read gap for 1 MiB reflects the host filesystem's warm page cache.
- SQLite `:memory:` removes database-file I/O, but it does not remove SQL execution, BLOB handling, or allocation costs. It is substantially slower than the map-backed filesystem for these operations.
- The database variants allocate about 27.5 KiB per 4 KiB write and about 9.6 MiB per 1 MiB write. Database reads allocate about 10 KiB and 2.1 MiB respectively. The memory filesystem write allocates one payload copy; its read path allocates only a small reader object.
- The 1 MiB database stat operation allocates approximately 2.1 MiB. This is an implementation inefficiency, not an inherent cost of SQL metadata lookup: the current database `stat` path calls `get` and materialises the complete BLOB even though stat only needs metadata. A metadata-only query should eliminate most of this cost.
- The memory filesystem is intentionally an in-process map-backed implementation. A Linux `tmpfs` benchmark would be a useful additional comparator: tmpfs still uses the kernel VFS and syscalls and should not be conflated with either this backend or SQLite `:memory:`.

## Historical three-backend baseline

The first passing benchmark run, before the memory filesystem was added, used a different hosted runner (AMD EPYC 7763). Its results are retained for historical reference only:

| Operation | Filesystem | SQLite disk | SQLite memory |
|---|---:|---:|---:|
| Write 4 KiB | 201.8 µs | 1.336 ms | 328.4 µs |
| Read 4 KiB | 7.15 µs | 125.7 µs | 87.2 µs |
| Write 1 MiB | 3.323 ms | 9.534 ms | 7.498 ms |
| Read 1 MiB | 49.5 µs | 3.777 ms | 3.442 ms |
| Stat (7-byte file) | 2.05 µs | 66.4 µs | 48.0 µs |
| List 100 files | 52.1 µs | 528.0 µs | 488.6 µs |

## Reproducing

Run on the target machine:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5 > storage-bench.txt
```

Compare repeated samples with `benchstat`. Keep the OS, filesystem, storage device, SQLite settings, power profile, and cache conditions consistent between runs.