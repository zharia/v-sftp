# Storage benchmark baseline

## Method

The benchmark compares storage operations beneath the SFTP protocol. Setup, schema creation, and fixture population are excluded from timed sections.

Backends:

- `filesystem`: ordinary host filesystem.
- `tmpfs`: a real Linux kernel filesystem mounted as `tmpfs`, using a temporary directory under `/dev/shm`. This exercises pathname lookup, kernel VFS, syscalls, page-cache/tmpfs data handling, and file metadata operations. It is not an in-process map or SQLite `:memory:`.
- `sqlite-disk`: SQLite database file on the runner filesystem.
- `sqlite-memory`: SQLite `:memory:` database with one open connection.
- `filesystem-sync`: host filesystem write with explicit `fsync`, retained as a separate durability comparison.

The tmpfs benchmark verifies that `/dev/shm` is listed as a `tmpfs` mount in `/proc/mounts`. It skips the tmpfs cases if that mount is unavailable; it never silently substitutes an in-process data structure.

Workloads include 4 KiB and 1 MiB reads/writes, stat of a small and a 1 MiB file, and listing a directory containing 100 files. The benchmark is serial and excludes SSH encryption, SFTP packet handling, network latency, and client behaviour.

## Latest validated results

New results are pending CI after replacing the invalid map-backed benchmark with the real tmpfs implementation and optimising SQLite BLOB handling. Do not use the historical map-backed figures below as filesystem performance data.

## Changes made alongside the benchmark correction

- SQLite reads now select only the directory flag and BLOB needed by the read path, rather than loading the full generic metadata entry. The `bytes.Reader` references the returned BLOB slice without a second payload-sized copy. Access-time updates remain intact.
- SQLite writes now grow their staging buffer geometrically instead of repeatedly allocating zero-filled growth slices for each 32 KiB write chunk.
- Creating a writer no longer performs two complete reads of an existing file merely to establish that the target is a regular file.
- `setstat` now reads metadata without loading the BLOB. It fetches and rewrites the payload only when a regular file's requested size actually changes.
- The earlier metadata-only `stat` optimisation remains in place.

These are implementation changes, not yet performance claims. The refreshed CI benchmark will quantify them.

## Benchmark semantics and limitations

- Host filesystem writes currently write and close without explicit `fsync`, matching the server path. SQLite commits have their own journaling and synchronous behaviour. Use the separate `filesystem-sync` benchmark when comparing durability costs.
- tmpfs is a kernel filesystem backed by RAM. It still incurs syscall and VFS costs and has different semantics from SQLite `:memory:`.
- SQLite `:memory:` removes database-file I/O, but still executes SQL and performs BLOB conversion and allocation.
- A single SQLite connection is used to make `:memory:` semantics deterministic and avoid benchmarking connection-pool contention.
- Results are machine-, kernel-, filesystem-, SQLite-build-, and cache-state-specific. Hosted-runner microbenchmarks are not capacity guarantees.

## Reproducing

Run on Linux with a mounted tmpfs at `/dev/shm`:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5 > storage-bench.txt
```

Compare repeated samples with `benchstat`. Keep OS/kernel, filesystem, storage device, SQLite settings, power profile, and cache conditions consistent between runs.
