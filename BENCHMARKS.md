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


### Bounded database-backed write staging

Database writes no longer accumulate the complete file in a Go byte slice before publishing it. Each writer receives a cryptographically random staging ID; `WriteAt` persists touched 32 KiB chunks into `sftp_file_write_staging`. The writer retains only its path, staging ID, mode, logical file size, and a bounded 1 MiB coalescing buffer in memory. It flushes accumulated chunks transactionally at the buffer limit or on Close, so heap use is bounded independently of total file size.

Aligned full-chunk writes (the normal SFTP write shape) are coalesced in memory up to 1 MiB and flushed as multi-row upserts, capped at 128 chunks / 512 bind parameters per statement for PostgreSQL compatibility. This avoids a database transaction for every 32 KiB SFTP packet. Partial and unaligned writes perform read-modify-write on only the affected staged chunks, preserving random-access and sparse-write semantics.

The file is not visible in `sftp_files` until `Close`. Close publishes metadata, replaces the live chunk set from staging, and deletes the staging rows in one transaction. Thus readers see either the previous complete file or the newly committed file, never a partially uploaded version. Failed publication leaves the staged data available for a retry. The staging table is created by the existing filesystem schema migration for both SQLite and PostgreSQL.

### Buffered write-path measurements

GitHub Actions run [#145](https://github.com/zharia/v-sftp/actions/runs/49307969573) measured the bounded 1 MiB coalescing buffer and direct publication of remaining buffered chunks inside the final atomic transaction.

| Workload | SQLite disk | SQLite memory |
|---|---:|---:|
| Write 4 KiB | 767 µs, 38.6 KiB/op | 240 µs, 38.6 KiB/op |
| Write 1 MiB | 6.57 ms, 1.07 MiB/op | 4.26 ms, 1.07 MiB/op |

The preceding per-`WriteAt` transaction implementation measured 2.01 ms / 38.7 KiB for a 4 KiB disk write and 301 ms / 35.9 KiB for a 1 MiB disk write. Coalescing therefore cuts the 1 MiB disk-write time by roughly 46×, while also reducing the transaction count from one per 32 KiB packet to one bounded staging flush plus the final publication transaction. Directly publishing the final in-memory remainder avoids an unnecessary staging commit for small files.

The 1 MiB write buffer is a deliberate bounded-memory trade-off: peak application buffering is independent of total file size, while a normal 1 MiB transfer can be assembled and committed in a small number of database transactions. These short CI measurements are comparative evidence, not production throughput guarantees.

### Abandoned write staging reclamation

The staging table now carries an `updated_at` lease timestamp. Every successful aligned or partial `WriteAt` refreshes the lease. Schema initialisation reclaims staging rows older than seven days, which covers abandoned uploads left by process termination while avoiding aggressive cleanup in multi-node deployments. The migration adds the timestamp to existing staging tables and backfills pre-existing rows before applying expiry. Active writers are not reclaimed merely because another gateway instance starts.

Reclamation is currently performed during filesystem schema initialisation, not by a background sweeper. A long-running process therefore does not continuously scan or delete staging rows; the next service start performs the bounded-age cleanup.

### Chunked ranged-read measurements

GitHub Actions run [#118](https://github.com/zharia/v-sftp/actions/runs/49303818269) measured the chunked payload implementation with a persistent open reader. The reader is opened before the timed loop, matching SFTP's open-file/read pattern; access-time updates are therefore not repeated for every ReadAt call. Range requests use a 1 MiB fixture and aligned offsets.

| Workload | SQLite disk | SQLite memory |
|---|---:|---:|
| 4 KiB range | 52.8 µs, 33.3 KiB/op | 44.7 µs, 33.3 KiB/op |
| 16 KiB range | 53.5 µs, 33.3 KiB/op | 44.2 µs, 33.3 KiB/op |
| 32 KiB range | 53.5 µs, 33.3 KiB/op | 45.4 µs, 33.3 KiB/op |
| 64 KiB range | 96.9 µs, 64.7 KiB/op | 84.8 µs, 64.7 KiB/op |
| 256 KiB range | 320.7 µs, 257.0 KiB/op | 295.4 µs, 257.0 KiB/op |
| Full 1 MiB read | 1.28 ms, 1.00 MiB/op | 1.21 ms, 1.00 MiB/op |

The aligned 32 KiB SFTP-sized read now returns one 32 KiB chunk. Allocation is approximately 33 KiB/op, versus approximately 2.1 MiB/op in the earlier whole-BLOB/SQL substring path. The earlier range measurements were around 2.36–3.21 ms, but their benchmark reopened the reader on every iteration; the new persistent-reader benchmark is more representative of an SFTP session, so the elapsed-time ratio is indicative rather than a strictly controlled algorithm-only comparison.

The 32 KiB chunk size deliberately matches the common SFTP request size. Unaligned reads that straddle a chunk boundary are covered by unit tests and fetch both intersecting chunks. The range sweep is a short CI smoke benchmark, not a substitute for longer repeated runs on the target deployment hardware.

The chunk representation has a write-side cost: a 1 MiB write creates 32 chunk rows. Inserts are batched into a single multi-row SQL statement per bounded batch, but the latest CI smoke sample still measured higher 1 MiB write latency than the former single-BLOB representation. This is the explicit trade-off for independently addressable range reads; chunk-size tuning should be based on representative read-size distributions before production rollout.

The set-based rename avoids payload-sized allocations and replaces per-descendant updates with one statement. Rename measurements remain in run #77:

| Workload | SQLite disk | SQLite memory |
|---|---:|---:|
| Rename directory containing 100 × 64 KiB files | 25.13 ms, 4.5 KiB/op | 17.32 ms, 4.5 KiB/op |

Run [#84](https://github.com/zharia/v-sftp/actions/runs/49301557064) also measured the one-query, indexed directory-list path: listing 100 entries took 220 µs on SQLite disk and 208 µs on SQLite `:memory:`, with 67.3 KiB/op and 2,351 allocations/op. The earlier baseline run #55 measured 426 µs / 114.4 KiB / 3,747 allocations for SQLite disk and 418 µs / 114.4 KiB / 3,747 allocations for SQLite memory. This is roughly half the elapsed time and 41% fewer allocations in these CI samples; the benchmark fixture is intentionally small, so a larger multi-directory fixture is still needed to quantify the parent index's scaling benefit.

### Chunked ranged-read measurements

GitHub Actions run [#116](https://github.com/zharia/v-sftp/actions/runs/49303714724) measured persistent open readers against a 1 MiB file. The reader is opened before the timer; each iteration measures only `ReadAt`. The range sweep uses the same fixture and offsets for each backend.

| Requested range | SQLite disk | SQLite memory |
|---|---:|---:|
| 4 KiB | 70.7 µs, 33.3 KiB/op | 47.3 µs, 33.3 KiB/op |
| 16 KiB | 73.4 µs, 33.3 KiB/op | 47.8 µs, 33.3 KiB/op |
| 32 KiB | 67.8 µs, 33.3 KiB/op | 49.5 µs, 33.3 KiB/op |
| 64 KiB | 125.0 µs, 66.2 KiB/op | 99.2 µs, 66.2 KiB/op |
| 256 KiB | 402.4 µs, 263.2 KiB/op | 337.0 µs, 263.2 KiB/op |
| 1 MiB | 1.498 ms, 1.05 MiB/op | 1.318 ms, 1.05 MiB/op |

The 32 KiB SFTP-style read improved from the earlier SQL-substring result of 2.36 ms / 66.9 KiB per operation to 67.8 µs / 33.3 KiB on SQLite disk (approximately 35× faster and 50% fewer allocated bytes). The in-memory SQLite result improved from 2.23 ms to 49.5 µs. This is the first measurement showing that the chunk representation has removed the former whole-BLOB SQL substring bottleneck.

The 4 KiB and 16 KiB requests still fetch one 32 KiB storage chunk, so their allocation footprint is similar to a 32 KiB request. Larger requests fetch each intersecting chunk once. These figures are short CI benchmark samples, not production SLAs; use repeated longer runs on representative hardware before tuning the chunk size.

## SQLite optimisations

The database backend includes these changes:

- Opening a read handle combines the access-time update with retrieval of the row ID, file type, and size in one `UPDATE ... RETURNING` statement.
- `dbBlobReaderAt` reads from a portable `sftp_file_chunks` table, selecting only the independently stored 32 KiB chunks intersecting the requested range. The common single-chunk read uses a cached prepared query; multi-chunk reads use a bounded range query. The reader is anchored to the stable row ID, so a directory rename does not invalidate an already-open reader.
- Range reads now avoid SQL substring extraction and whole-BLOB materialisation. A request may fetch up to one chunk of alignment overhead (32 KiB chunks); multi-chunk requests fetch only the intersecting chunks. This is bounded database I/O, not zero-copy: each returned chunk is still materialised by `database/sql`.
- Writes grow the staging buffer geometrically rather than repeatedly allocating zero-filled growth slices for each 32 KiB write chunk.
- Writer creation checks only the existing target's directory flag; it no longer loads an existing file's BLOB just to decide whether the target is a directory.
- Remove and rename existence/type checks use metadata-only queries rather than fetching payloads.
- Renaming a file or directory subtree is a single set-based SQL `UPDATE` of `path` and `parent_path`. It neither reads nor rewrites descendant BLOBs and retains row IDs for open readers.
- A persisted, indexed `parent_path` column scopes directory listings to direct children. Startup migration adds the column to existing databases, backfills only legacy nested paths, and creates `(user_id,parent_path)` index. Directory validation and listing share one metadata-only query; parent-directory checks during create/write also use metadata-only `stat`. SFTP `RMDIR` rejects non-empty directories using a single indexed direct-child lookup and deletes only an empty directory; it no longer recursively removes a subtree.
- `setstat` reads metadata without loading payloads. Chunked files are truncated by deleting surplus chunk rows and trimming the final chunk; extensions are represented as zero-filled sparse ranges.
- `stat` queries metadata columns directly and never loads the BLOB.

These changes are covered by the Go test suite and allocation benchmarks. Chunk storage and range selection use ordinary SQL supported by both configured SQLite and PostgreSQL backends. Startup migration moves legacy inline BLOBs into 32 KiB chunks one file per transaction, reading the source BLOB in bounded slices so migration memory does not grow with the aggregate legacy payload volume. The old payload column is cleared only after that file's chunks have been written. New writes and file removals update chunk rows transactionally.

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

The ranged-read workload now sweeps 4, 16, 32, 64, 256, and 1,024 KiB requests against the same 1 MiB fixture. This identifies the latency/allocation crossover and prevents tuning the SQL read strategy around a single arbitrary 32 KiB request size.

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


## End-to-end SFTP comparison: OpenSSH vs v-sftp

The dedicated [OpenSSH SFTP storage comparison workflow](.github/workflows/openssh-sftp-benchmarks.yml) measures the real protocol path using the same OpenSSH `sftp` client against two servers on the same Linux runner:

- OpenSSH `internal-sftp` writing ordinary files to an isolated host directory.
- v-sftp running as a daemon with its SQLite-backed virtual filesystem.

It measures 4 KiB, 1 MiB, 8 MiB and 32 MiB uploads and downloads, with ten repetitions per direction and backend by default. SSH compression is disabled, client buffering and outstanding request count are fixed, and every downloaded payload is SHA-256 verified. Results include individual timings, median and dispersion statistics, and post-run allocated storage footprints. A concurrent-client workload additionally tests 1, 2 and 4 simultaneous persistent SFTP workers over ten repetitions, reporting aggregate throughput and run-level distributions. See [the benchmark methodology](bench/README-openssh-sftp.md).

The latest end-to-end run [#32](https://github.com/zharia/v-sftp/actions/runs/49690067234) completed ten repetitions at 1, 2 and 4 concurrent clients for each backend, with all 60 concurrent downloads SHA-256 verified. SQLite aggregate upload throughput rose only 3.2% from one to four workers, compared with 152.7% for OpenSSH; aggregate download throughput rose 39.3% for SQLite and 138.3% for OpenSSH. At four workers OpenSSH delivered 5.26× SQLite upload throughput and 2.11× download throughput. The run used SQLite DELETE journal mode and integrity_check passed. This reinforces concurrency scaling as the next performance bottleneck to profile in the SQLite-backed write path. See the run-specific tables, storage accounting and interpretation in [the comparison report](bench/README-openssh-sftp.md#latest-verified-ten-repetition-ci-result).

This is intentionally distinct from the Go storage microbenchmarks and lwext4 RAM-block-device benchmark above. It includes SSH authentication, SFTP framing, session setup, and the actual production server/storage integration. Both servers share one runner and backing volume, making the comparison controlled but still specific to the GitHub-hosted runner; it is not a production capacity guarantee.


### Controlled SQLite WAL experiment — run #39

[Run #39](https://github.com/zharia/v-sftp/actions/runs/49695745372) completed successfully on the isolated `experiment/sqlite-wal` branch. It passed all 80 fresh-session, 20 persistent-session and 60 concurrent download SHA-256 checks; SQLite integrity_check returned `ok`, with 360 write-diagnostic samples and no SQLite lock/busy errors. Compared with DELETE-mode run #38, WAL reduced SQLite upload throughput: at four workers median aggregate upload was 54.73 MiB/s versus 112.55 MiB/s (51.4% lower), while four-worker download rose from 190.86 to 219.19 MiB/s. Accumulated staging commit time rose from 6.75 s to 22.05 s and publication commit time from 2.63 s to 15.95 s. The post-run WAL file remained 216,979,832 bytes. **Decision: retain DELETE as the production default; WAL is not adopted.** Full tables, methodology caveats and storage accounting are in [the run #39 report](bench/README-openssh-sftp.md#controlled-sqlite-wal-experiment--run-39).


### 4 MiB SQLite buffer experiment — run #40

[Run #40](https://github.com/zharia/v-sftp/actions/runs/49698803124) passed all 80 fresh-session and 60 concurrent download SHA-256 checks; SQLite integrity_check returned `ok`. Raising the staging buffer from 1 MiB to 4 MiB cut diagnostic flushes from 3,690 to 900 and accumulated staging commit time from 6.75 s to 3.80 s, but concurrency throughput remained effectively unchanged (four-worker SQLite upload 113.35 versus 112.55 MiB/s). The 32 MiB upload diagnostic median `WriteAt` time was worse (191.99 versus 146.92 ms), so the result is not a clear win. Production remains at 1 MiB pending repeatability evidence. Full results and caveats: [4 MiB experiment report](bench/README-openssh-sftp.md#controlled-4-mib-sqlite-write-buffer-experiment--run-40).


### 4 MiB buffer repeatability check — run #41

[Run #41](https://github.com/zharia/v-sftp/actions/runs/49698852252) completed successfully and passed all 80 fresh-session, 20 persistent-session and 60 concurrent download SHA-256 checks. SQLite DELETE mode and integrity_check `ok` were confirmed; no lock/busy, panic or ERROR messages appeared. However, the repeat did not reproduce run #40: four-worker SQLite upload/download medians fell from 113.35/190.96 to 45.97/137.62 MiB/s. Both backends were slower, so runner-level variation is present, but SQLite's regression was much larger. Accumulated staging fence/upsert/commit times were 50.04/15.70/14.48 s, compared with 20.37/10.01/3.80 s in #40; these are summed diagnostic durations, not wall-clock, and fence time includes lock acquisition plus SQL. The 4 MiB buffer still reduced flush count to 900, but this did not yield a repeatable throughput gain. **Keep the production 1 MiB buffer and DELETE journal mode; reject promotion of 4 MiB and defer further buffer-size experiments.** Next investigate SQLite writer/fencing/commit contention with instrumentation that separates lock acquisition, SQL execution and commit. Full repeatability tables and caveats: [run #41 report](bench/README-openssh-sftp.md#4-mib-sqlite-buffer-repeatability-check--run-41).


### SQLite lock and connection-pool investigation — run #44

[Run #44](https://github.com/zharia/v-sftp/actions/runs/49709370696) completed successfully with syscall tracing and Go SQL-pool statistics enabled. All 80 fresh-session, 20 persistent-session and 60 concurrent download SHA-256 checks passed; SQLite integrity_check returned `ok`; no lock/busy, panic or ERROR strings appeared.

The 360 upload samples reported **zero `database/sql` pool waits and zero pool-wait duration**. The pool used at most four open connections (three in use at once); `MaxOpenConnections=0` confirms the pool was unlimited. This provides no evidence of connection-pool queuing in this traced workload; the tracer can change scheduling, so the result should not be generalized beyond this run.

The syscall trace contained 47,271 completed SQLite `F_SETLK` operations and no `EAGAIN`/`EACCES` file-lock failures. It recorded 13,112 `fsync` calls (2.379 s accumulated) and 143,789 `nanosleep` calls (13.197 s). The sleep calls are not attributed to SQLite's busy handler: the requested intervals were commonly tens of microseconds, and no failed lock attempts were observed. The parser reports completed syscall records; unfinished/resumed entries mean its totals are not a count of every syscall entry.

Application diagnostics accumulated 97.139 s in the staging lease-fence phase, 21.549 s in staging upsert execution, 40.298 s in staging commits, 16.496 s in final publication fencing, 86.195 s in final publication SQL and 5.185 s in final publication commits. These are summed per-upload phase durations, not wall-clock time. Fence timings combine lock acquisition and the lease UPDATE; they are not pure lock-wait. **This was a traced run, so neither its throughput nor absolute phase timings should be compared with untraced runs #38–#41.**

**Conclusion:** pool waiting was not observed in this traced workload; repeated failed POSIX lock attempts were not captured, but tracer-induced scheduling changes prevent ruling out lock contention in ordinary execution. The next investigation should isolate transaction connection acquisition, first-write/lease-fence execution, staging upserts and commit latency without strace, while retaining DELETE mode and the production 1 MiB staging buffer. Full methodology, caveats and phase tables: [run #44 report](bench/README-openssh-sftp.md#sqlite-lock-and-connection-pool-investigation--run-44).


### Untraced SFTP CPU profile — run #49

[Run #49](https://github.com/zharia/v-sftp/actions/runs/49768222394) completed successfully with a valid 123 KiB Go CPU profile (116.34 s capture; 73.49 s sampled CPU). The workflow now gracefully terminates v-sftp and flushes the profile before artifact staging; the earlier run #47 profile was empty and is not used. All 80 fresh-session, 20 persistent-session and 60 concurrent download hashes passed; 360 upload diagnostics were collected; SQLite DELETE mode and integrity_check `ok` were confirmed.

The profile attributes 31.60% cumulative sampled CPU to SQLite VDBE execution, 21.57% to chunked `dbBlobReaderAt.ReadAt`, and 17.74% to staged `dbWriter.flushStagedLocked` (cumulative stack percentages overlap). SSH ChaCha20 encryption accounts for about 20.0% cumulative, with Poly1305 also visible. The largest flat bucket is `internal/runtime/syscall.Syscall6` at 24.74%; sampled stacks include SSH socket writes, SQLite pwrite during commit, and allocator mmap/munmap. This is not a pure lock-wait measurement. Four-worker medians were 119.25/203.09 MiB/s (SQLite upload/download) and 327.19/385.84 MiB/s (OpenSSH). **No production tuning is justified by this profile alone; retain DELETE mode and the 1 MiB staging buffer.** Full profile analysis and caveats: [run #49 report](bench/README-openssh-sftp.md#untraced-go-cpu-profile--run-49).
