# Storage benchmark baseline

## Method

The Go benchmark compares the production storage operations beneath the SFTP protocol:

- `filesystem`: ordinary host filesystem.
- `sqlite-disk`: SQLite database file on the runner filesystem.
- `sqlite-memory`: SQLite `:memory:` database with one open connection.

A separate filesystem benchmark uses **lwext4**, a real ext4 filesystem implementation, with its block-device callbacks backed by a bounded in-process RAM disk. The benchmark does not use tmpfs, Afero, MemMapFs, or a map pretending to be a filesystem. The RAM disk is a byte array exposed only as 512-byte sectors through lwext4's block-device interface; lwext4 performs ext4 formatting, mounting, block allocation, inode and directory management, extents, journaling, and file operations on that medium.

The CI workflow checks out lwext4 at pinned commit `b2d8fe025940cf4091fc40334aedd64d56034cdc`, builds its library, compiles [the benchmark harness](bench/lwext4-ramfs/main.c) against the upstream RAM block-device example, and runs it. Formatting, mount setup, and fixture creation occur before timed sections. The ext4 benchmark reports 4 KiB and 1 MiB reads/writes, inode-existence lookups for small and large files, and listing a directory containing 100 files.

This is a filesystem-engine benchmark, not an end-to-end SFTP benchmark. It excludes SSH encryption, SFTP packet framing, network latency, and client behaviour. It is also distinct from the Go filesystem and SQLite benchmarks: lwext4 is C code and its results are reported separately, not deceptively folded into Go's `ns/op` table.

## Latest results

GitHub Actions runs [#55](https://github.com/zharia/v-sftp/actions/runs/49298899051) and [#56](https://github.com/zharia/v-sftp/actions/runs/49299074390), 2026-12-14, passed the Go tests, build, Go storage benchmarks, lwext4 library build, and RAM-block-device filesystem benchmark. Run #56 uses the final 250 ms Go benchmark smoke duration.

### lwext4 ext4 on RAM block device

- Upstream: `gkostka/lwext4` commit `b2d8fe025940cf4091fc40334aedd64d56034cdc`
- RAM medium: 16 MiB byte array, exposed through 512-byte sector callbacks.
- Filesystem: ext4, 4 KiB blocks, journaling enabled.
- Timed regions exclude mkfs, mount, and fixture setup.
- Results below are C filesystem API measurements from the CI runner.

| Operation | Size | Time/op | Throughput |
|---|---:|---:|---:|
| Write | 4 KiB | **4.37 µs** | 893.6 MiB/s |
| Write | 1 MiB | **53.28 µs** | 18,769.9 MiB/s |
| Read | 4 KiB | **720 ns** | 5,429.0 MiB/s |
| Read | 1 MiB | **34.47 µs** | 29,012.2 MiB/s |
| Inode lookup | 4 KiB file | 490 ns | — |
| Inode lookup | 1 MiB file | 496 ns | — |
| List 100 files | directory | 15.35 µs | — |

The RAM filesystem is an actual ext4 implementation operating on a memory-resident block device. The old tmpfs figures have been retired.

### Go storage backend baseline from run #55

| Operation | Host filesystem | SQLite disk | SQLite memory |
|---|---:|---:|---:|
| Write 4 KiB | 358.5 µs | 1.998 ms | 119.9 µs |
| Read 4 KiB | 3.48 µs | 77.2 µs | 60.1 µs |
| Write 1 MiB | 4.21 ms | 4.56 ms | 2.42 ms |
| Read 1 MiB | 46.5 µs | 4.90 ms | 4.81 ms |
| Stat (7-byte file) | 922 ns | 30.3 µs | 25.1 µs |
| Stat (1 MiB file) | 960 ns | 57.0 µs | 44.0 µs |
| List 100 files | 32.1 µs | 426.4 µs | 418.4 µs |

The separate host-filesystem durability comparison measured 617.5 µs for 4 KiB writes and 6.01 ms for 1 MiB writes with explicit `fsync`.

**Important comparison boundary:** lwext4 figures are from a C filesystem API using one large write call per file, while the Go figures measure v-sftp's Go storage adapters (which issue 32 KiB chunks for writes). They are useful for comparing the relative scale of real ext4-on-RAM operations against the current Go storage backends, but are not a controlled language-neutral benchmark or a claim that lwext4 is a drop-in replacement for v-sftp storage.

## SQLite optimisations

The database backend includes these changes:

- Reads combine the access-time update and BLOB retrieval in one `UPDATE ... RETURNING` statement, supported by both SQLite and PostgreSQL.
- Reads select only the directory flag and BLOB required by the read path; `bytes.Reader` references the returned slice without another payload-sized copy.
- Writes grow the staging buffer geometrically rather than repeatedly allocating zero-filled growth slices for each 32 KiB write chunk.
- Writer creation checks only the existing target's directory flag; it no longer loads an existing file's BLOB just to decide whether the target is a directory.
- Remove and rename existence/type checks use metadata-only queries rather than fetching payloads.
- `setstat` reads metadata without loading the BLOB. It fetches and rewrites the payload only when the requested regular-file size actually changes.
- `stat` queries metadata columns directly and never loads the BLOB.

These changes are covered by the Go test suite and allocation benchmarks. SQLite reads still materialise the requested BLOB through `database/sql`; a true streaming/chunked BLOB path remains a separate optimisation because it needs careful handling across SQLite and PostgreSQL drivers.

## Interpretation and limitations

- lwext4's RAM block device eliminates physical-device latency while retaining real ext4 filesystem work and the block-device boundary. It is the relevant filesystem-engine comparison requested here.
- SQLite `:memory:` removes database-file I/O but still executes SQL and performs BLOB conversion and allocation. It is not a filesystem.
- Host filesystem results depend on the runner's filesystem, page cache, and storage device.
- The lwext4 benchmark uses a 16 MiB RAM disk, 512-byte sectors, a 4 KiB ext4 block size, and journaling enabled. Its configuration must remain fixed when comparing revisions.
- The lwext4 benchmark is a separate C benchmark. Do not compare its values to Go benchmark allocation counts or claim that it measures the v-sftp production code path.
- Upstream lwext4 contains GPL-2.0-licensed source modules (including extents); the benchmark fetches and builds it only in CI and does not add it as a production dependency or vendor its source into this repository. Review licensing separately before distributing a binary linked against lwext4.

## Reproducing

The Go storage benchmarks:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5
```

The lwext4 benchmark requires Linux, a C compiler, CMake, and Make:

```sh
git clone https://github.com/gkostka/lwext4.git
cd lwext4
git checkout b2d8fe025940cf4091fc40334aedd64d56034cdc
make generic
cmake --build build_generic --target lwext4 --parallel 2
cd ..
cc -O2 -pthread \
  -Ilwext4/include \
  -Ilwext4/build_generic/include \
  -Ilwext4/examples/blockdev-template \
  bench/lwext4-ramfs/main.c \
  lwext4/examples/blockdev-template/my_blockdev.c \
  lwext4/examples/blockdev-template/ram_storage.c \
  lwext4/build_generic/src/liblwext4.a \
  -o lwext4-ramfs-bench
./lwext4-ramfs-bench
```

Keep the lwext4 commit, filesystem geometry, journal setting, RAM-disk size, compiler, and optimisation flags fixed between runs.
