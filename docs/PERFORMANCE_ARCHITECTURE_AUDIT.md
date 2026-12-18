# v-sftp storage performance architecture audit

**Repository:** `zharia/v-sftp`  
**Branch:** `workstream/storage-adapter`  
**Audit scope:** Historical SFTP data path, Couchbase Lite filesystem persistence, concurrency, recovery and benchmark behaviour.

> **Historical document.** This audit describes an earlier Couchbase Lite-backed filesystem implementation and predates the CompactFS filesystem adoption. Its architecture descriptions and performance measurements are not measurements of the current CompactFS data path. The current storage architecture and validation state are documented in [the CompactFS workstream](workstreams/storage-adapter.md) and [the roadmap](../ROADMAP.md).


## Executive finding

The original performance deficit was predominantly caused by the storage adapter's data model and transaction lifecycle, not by proof that Couchbase Lite itself is unsuitable.

The original implementation created a separate Couchbase Lite blob for every 32 KiB chunk, serialized a large chunk-reference map into each file document, opened a native blob stream for each chunk read, and performed redundant durable transactions around ordinary writes. A single global engine mutex serializes storage operations. Full Sync durability is enabled.

The first redesign has brought 16 MiB sequential upload throughput to approximately OpenSSH parity. Download throughput has improved but remains below OpenSSH. Metadata, random-write and concurrent-upload workloads remain substantially slower and are now the priority.

## Paired benchmark results

The figures below compare v-sftp and OpenSSH within the same GitHub-hosted runner invocation. They are not cross-run comparisons.

| Workload | v-sftp | OpenSSH | Assessment |
|---|---:|---:|---|
| 1 MiB upload | 86.5 MB/s | 115.7 MB/s | v-sftp 25% slower |
| 1 MiB download | 280 MB/s | 428 MB/s | v-sftp 35% slower |
| 16 MiB upload | 159 MB/s | 155 MB/s | Near parity |
| 16 MiB download | 440 MB/s | 647 MB/s | v-sftp 32% slower |
| Metadata lifecycle | 7.41 ms | 0.50 ms | v-sftp ~15x slower |
| Random-offset write | 4.99 ms | 0.22 ms | v-sftp ~23x slower |
| Append | 4.88 ms | 0.22 ms | v-sftp ~22x slower |
| Concurrent upload | 10.4 MB/s | 150 MB/s | v-sftp ~14x slower |

Allocation and resource observations from the same run:

- 16 MiB upload: approximately 63.4 MB/op and 13,102 allocations for v-sftp, versus 173 KB/op and 4,813 allocations for OpenSSH.
- 16 MiB download: approximately 67.8 MB/op versus 43.8 MB/op.
- Metadata lifecycle: approximately 122 KB/op versus 3 KB/op.
- Process-wide filesystem output: approximately 3.51 GB for v-sftp versus 61 MB for OpenSSH.
- Peak RSS was comparable at approximately 225 MB and 228 MB respectively.

The filesystem-output figure is an aggregate over time-based benchmark loops, not a normalized per-operation write-amplification measurement. A fixed-iteration I/O benchmark is required to quantify that ratio precisely.

## Root causes and changes

### 1. Per-chunk blob creation and document size

**Original defect:** a 16 MiB sequential file could create 512 independent 32 KiB blobs and maintain hundreds of references in its node document.

**Implemented:** contiguous dirty chunks are coalesced into blobs capped at 4 MiB. The node document now stores a sorted sparse extent list containing start chunk, count, blob reference and byte offset. A contiguous 16 MiB upload therefore creates at most four blobs and four extent records.

Random writes replace only the affected extent range. Existing extents are split around the replacement and the right-hand extent retains its correct offset. Sparse holes remain absent rather than being materialized.

The new implementation continues to read legacy direct-blob chunk maps and the transitional shared-blob chunk-map format. New extent-only files require the new binary; older binaries cannot read them. Deployment must therefore be forward-only unless the database is restored from a pre-upgrade backup.

### 2. Read path

**Original defect:** the native layer opened a blob stream for every logical 32 KiB chunk.

**Implemented:** the native C reader resolves an extent and reads across its contiguous range in one blob stream operation. Go calculates the remaining readable span in that extent. Sparse holes are skipped without a CBL call for every empty chunk.

Tests cover reads across logical chunk boundaries, extent splitting after a middle-of-file overwrite, sparse reads and legacy chunk references.

### 3. Ordinary write lifecycle

**Original defect:** ordinary Close first persisted a staging document and then performed a second publication transaction, despite the client not requesting an intermediate Sync.

**Implemented:** ordinary Close flushes dirty extents and publishes the final node directly in one transaction. Explicit Sync still persists a recoverable stage document and lease.

File-content updates no longer rewrite the parent directory document. POSIX directory modification time tracks directory-entry changes, not changes to the contents of an existing child file.

### 4. Writer ownership and durable lease overhead

**Original defect:** BeginWrite performed a durable writer-lease or name-reservation transaction, with periodic heartbeat transactions, before final publication. This added durable metadata work to every file open and created contention for small and concurrent writes.

**Implemented:** the engine uses an in-process writer registry for existing nodes and pending names. The exclusive database process lock prevents a second process from legitimately owning the same database. Ordinary BeginWrite now reads the current revision and acquires an in-memory ownership key without a database write. Publication validates the base revision. Explicit Sync still persists a recoverable stage and lease. Recovery preserves stages owned by active in-process writers and reclaims expired stages after process restart. Pending new-file writers remain attached to their path across rename operations.

**Measured effect (benchmark run 49922388809, before the connection-pool change):**

| Workload | Durable-lease implementation | Process-local ownership |
|---|---:|---:|
| Metadata lifecycle | 7.41 ms | 1.31 ms |
| Random-offset write | 4.99 ms | 0.94 ms |
| Append | 4.88 ms | 0.65 ms |
| Concurrent upload | 10.4 MB/s | 49.9 MB/s |
| Storage 4 KiB write | ~2.8 MB/s | ~10.4 MB/s |
| Storage 1 MiB write | ~124 MB/s | ~278 MB/s |

The paired OpenSSH results in the latter run were 0.34 ms metadata, 0.16 ms random write, 0.16 ms append and 227 MB/s concurrent upload. Thus the transaction reduction is material, but concurrent upload still lagged by about 4.5x and small metadata/write operations remained 4–6x slower. The per-operation allocation counts did not materially improve.

### 5. Independent Couchbase Lite writer connections

**Implemented:** Engine.Open creates a bounded pool of four independent Couchbase Lite database handles for writers. Each active Writer exclusively owns one handle for its lifetime. Base/stage reads, explicit Sync and Abort no longer pass through the primary Engine mutex. The primary handle remains responsible for namespace operations and ordinary filesystem readers. Engine.Close aborts outstanding writers, waits for checked-out handles to return, then closes the pool and primary handle.

The independent-handle benchmark (run 49924660905) showed only a modest concurrency gain: concurrent upload moved from 49.9 to 54.6 MB/s, while OpenSSH achieved 213 MB/s in the paired run. 16 MiB upload was 222 MB/s versus OpenSSH's 190 MB/s; download was 568 MB/s versus 859 MB/s. Metadata, random-write and append latency remained approximately 4–6 times slower. Allocations remained high. Independent handles are therefore useful for isolation and concurrency, but do not by themselves remove the dominant commit cost.

The design uses Couchbase Lite's documented multiple-instance model: independent handles can open the same database file and must be closed separately. Tests verify cross-handle visibility after commit, four independent writers committing concurrently without losing directory entries, and shutdown of active writers.

### 6. Batched durable publication

**Implemented in the current revision:** Writer.Close now submits publication to a dedicated commit coordinator. The coordinator gathers simultaneously ready writers for up to 1 ms (only when multiple writers are active), up to a batch of 16, then creates their blobs and publishes their node/parent documents inside one Couchbase Lite transaction. Full Sync remains enabled: a batch is one durable transaction rather than many separate durable transactions. This amortises transaction and fsync overhead without weakening the configured durability guarantee.

A dedicated commit database handle performs the batch. A database-wide write mutex serializes writes across the independent CBL handles and the primary handle, preventing overlapping transaction races; namespace operations and batched commits use the same lock order. Dirty buffers are cleared only after the batch transaction commits, so failed commits remain retryable. Expected per-file conflicts are isolated; a fatal storage error rolls back the batch and is returned to the affected waiters.

The concurrent-writer test synchronizes four Close calls and asserts that the coordinator actually commits more than one writer in a batch, then verifies every file's content.

**Measured effect (benchmark run 49926543344):** batching did not close the throughput gap. Concurrent upload was 43.3 MB/s against OpenSSH's 227 MB/s; 16 MiB upload was 191 MB/s against 290 MB/s; 16 MiB download was 685 MB/s against 989 MB/s. Metadata was 1.41 ms against 0.32 ms, random-offset write 1.03 ms against 0.17 ms, and append 0.70 ms against 0.17 ms. Concurrent upload allocations fell from about 478 KiB/2,384 allocations per operation in the independent-handle run to about 443 KiB/1,932 allocations, but throughput did not improve. The commit coordinator is retained for transaction amortisation and correctness, not claimed as the performance fix.

Core unit tests, race-check, integration tests, SFTP protocol tests, end-to-end acceptance, FUSE acceptance, container acceptance and Kubernetes PVC cold-backup/restore passed for the current revision.

### 8. Streaming blob writes and reader-stream reuse

**Implemented in the current revision:**

- Replaced the filesystem's one-shot CBLBlob_CreateWithData path with CBLBlobWriter_Create / CBLBlobWriter_Write and CBLBlob_CreateWithStream.
- Dirty contiguous chunks are streamed through a reusable 1 MiB buffer. The maximum contiguous blob run is now 16 MiB rather than 4 MiB, so a 16 MiB sequential upload becomes one blob instead of four, without allocating a 16 MiB coalescing buffer.
- Native readers now retain the current CBLBlobReadStream across ReadAt calls and avoid redundant seeks for sequential reads.
- Reader.ReadAt no longer takes the engine-wide mutex for each native read; it uses the reader's own lock and its retained document/stream. Writer reads already use their own reader handles.

The 32 KiB logical chunk map and sparse extents remain intact, so random writes, truncation, sparse files and legacy chunk references retain their existing representation. The new paired benchmark will measure the combined effect on allocations, sequential throughput and downloads.

### 9. Durability

Couchbase Lite C Full Sync remains enabled. The native configuration currently requests full synchronous durability. Couchbase documentation warns that Full Sync can materially reduce performance; however, weakening it without a defined crash-consistency contract would be reckless. The current changes preserve the durability policy. Any change must distinguish intermediate staging from final publication and be validated with crash/power-loss recovery tests.

### 10. Remaining architectural bottlenecks

- **Namespace and reader serialization:** the primary engine handle still serializes metadata operations and ordinary filesystem reads. Writer commits now use independent handles, but Couchbase Lite/SQLite may still serialize physical database writes internally. The new benchmark will show whether the remaining concurrency deficit is in the adapter lock, CBL transaction coordination, blob storage or Full Sync.
- **Go/C/JSON copies:** GetJSON and PutJSON still copy and marshal whole documents across the cgo boundary. Typed Fleece access for node metadata and blob extents should reduce metadata allocations and avoid decoding content references for Stat/Lookup operations.
- **Blob staging allocations:** dirty chunks still require assembly into bounded contiguous buffers before blob creation. A native streaming blob-writer path should reduce peak allocations and copies.
- **Durability cost:** Full Sync and transaction commit cost remain. Do not disable Full Sync by default merely to improve a benchmark.
- **Write amplification:** the aggregate process output remains much higher than OpenSSH. Add fixed-iteration database-file and WAL byte accounting, transaction counts, blob counts and fsync measurements before attributing the remaining amplification to Couchbase Lite itself.

## Separate persistence migration

The account/authentication store still uses the legacy `database/sql` subsystem, while filesystem metadata and payload blobs use Couchbase Lite. This split is not the primary cause of the bulk SFTP throughput deficit, but it remains outstanding against the earlier instruction to migrate the remaining SQLite/metadata persistence to Couchbase Lite and remove the old system. It should be completed with an import path and data-preservation tests, not by deleting the SQL store before account and credential migration is verified.

## Next optimisation sequence

1. Benchmark the streaming blob writer, 16 MiB extents and cached native reader streams against the same OpenSSH baseline.
2. Add fixed-iteration write-amplification instrumentation and transaction/blob counters.
3. Replace remaining hot-path whole-document JSON round-trips with typed Fleece reads/writes.
4. Profile remaining blob-save and Full Sync costs before changing durability.
5. Re-run paired SFTP/OpenSSH benchmarks after the account migration, shared-blob batching and contiguous blob-write changes; use profiles to select the next bottleneck.


## 11. Corrected process-isolated benchmark and allocation findings

Run [49987943448](https://github.com/zharia/v-sftp/actions/runs/49987943448) moved the v-sftp server into its own process. This corrects a material flaw in the earlier harness: the old v-sftp allocation count included both the Go SFTP client and Go SFTP server, while the OpenSSH comparison included only the Go client. The earlier 60 MB versus 160 KB comparison was therefore invalid.

With client and server accounting separated, large-transfer client allocations are effectively at parity:

- 16 MiB upload: v-sftp approximately 162–171 KB/op; OpenSSH approximately 173 KB/op.
- 16 MiB download: v-sftp approximately 43.2–44.1 MB/op; OpenSSH approximately 43.4–44.0 MB/op.
- Metadata, random-write and append client allocations are also comparable.

The paired throughput results on that runner were:

| Workload | v-sftp | OpenSSH |
|---|---:|---:|
| 16 MiB upload | 143–176 MB/s | 165–174 MB/s |
| 16 MiB download | 544–547 MB/s | 660–679 MB/s |
| Metadata lifecycle | 3.0–3.1 ms | 0.48–0.52 ms |
| Random-offset write | 1.48–1.55 ms | 0.21–0.23 ms |
| Append | 1.09–1.49 ms | 0.21–0.23 ms |
| Concurrent upload | 20.6–27.2 MB/s | 119–185 MB/s |

The remaining performance deficit is concentrated in the server and storage paths, not the client allocation profile.

### 11.1 Server-side allocation profile

The isolated Go server profiles show:

- Upload path, across three 16 MiB profile iterations: about 61.5 MB in `ssh.transport.readPacket`, 61.4 MB in `pkg/sftp.recvPacket`, 28.9 MB in the storage chunk-buffer pool and 3.1 MB in the blob stream buffer pool.
- Download path: about 66.8 MB in `sshFxpReadPacket.getDataSlice`, plus SSH/SFTP packet receive allocations.
- Metadata path: whole-document `GetJSON`/GoBytes and JSON decoding are visible, but the CPU profile is dominated by cgo calls and Couchbase Lite transaction operations.

The upload CPU profile also attributes roughly 10% of sampled server CPU to memory clearing and another 10% to memory copying. The download profile attributes roughly 10% to memory clearing in the read path. The latest storage revision removes redundant full-buffer clearing while preserving zero-filled sparse holes and scrubbing buffers before they enter the shared pool.

### 11.2 SFTP packet buffer reuse

The pinned `github.com/pkg/sftp v1.13.9` provides the experimental `WithRSAllocator()` request-server option. It reuses packet pages for inbound requests and outbound read data, directly targeting the largest SFTP-layer allocation sites identified above. It is now enabled in the production server and exercised by integration/benchmark servers. The allocator retains pages for the lifetime of a session, so the benchmark records server-process maximum RSS as well as allocations and throughput.

### 11.3 Full Sync isolation

Production continues to open Couchbase Lite with `fullSync=true`. A benchmark-only constructor now permits the disposable SFTP benchmark database to run with Full Sync disabled. This is strictly an experiment to quantify transaction durability cost; it is not a production configuration and does not weaken the application's durability contract. The benchmark batch compares metadata, random-write, append and concurrent-upload workloads with Full Sync enabled and disabled.

The next decision is evidence-led: if disabling Full Sync materially improves these workloads, define a crash-consistent durability design before changing production policy. If it does not, focus on metadata document access, transaction batching and lock contention instead.


## 12. Packet allocator and durability experiment results

Run [49989476586](https://github.com/zharia/v-sftp/actions/runs/49989476586) completed successfully with the packet allocator enabled and process-level resource accounting.

### 12.1 Allocator impact

The isolated upload server profile across three 16 MiB transfers changed as follows:

- `pkg/sftp.recvPacket`: approximately 61.4 MB before allocator reuse, approximately 0.6 MB afterwards.
- SSH transport `readPacket` remains approximately 61.5 MB; this is in `golang.org/x/crypto/ssh`, not Couchbase Lite.
- Storage chunk-buffer allocations remain approximately 16.6 MB across the three profiled transfers.
- Download response allocation moved from `sshFxpReadPacket.getDataSlice` to the allocator's page pool. The previous 66.8 MB hotspot is no longer present; the allocator accounts for approximately 28.6 MB across the three profiled downloads.

This is a meaningful allocation reduction in the SFTP protocol layer. It does not eliminate the separate SSH transport allocations or the adapter's chunk-buffer allocations. Server child processes in the full batch showed peak RSS in the tens of megabytes; the allocator did not produce runaway memory retention in these tests.

### 12.2 Full Sync cost

The benchmark-only Full Sync comparison measured:

| Workload | Full Sync on | Full Sync off | Improvement |
|---|---:|---:|---:|
| Metadata lifecycle | 1.60–1.66 ms | 1.18–1.22 ms | about 26% |
| Random-offset write | 1.03–1.06 ms | 0.84–0.88 ms | about 18% |
| Append | 0.75–0.79 ms | 0.54–0.59 ms | about 25% |
| Concurrent upload | 40.7–45.6 MB/s | 42.0–47.9 MB/s | marginal |

Full Sync is a contributor to small metadata/write latency, but not the dominant cause of the concurrent-upload deficit. Production therefore remains on `fullSync=true`; the measured gain does not justify weakening crash durability.

### 12.3 Remaining paired performance gap

With the allocator and read-buffer clearing changes:

| Workload | v-sftp | OpenSSH |
|---|---:|---:|
| 16 MiB upload | 216–233 MB/s | 277–357 MB/s |
| 16 MiB download | 867–969 MB/s | 935–1,155 MB/s |
| Metadata lifecycle | 1.60–1.66 ms | 0.32–0.34 ms |
| Random-offset write | 1.03–1.06 ms | 0.15–0.16 ms |
| Append | 0.75–0.79 ms | 0.15 ms |
| Concurrent upload | 40.7–45.6 MB/s | 171–281 MB/s |

Client allocations remain comparable with OpenSSH. The outstanding issue is server-side serialization and CBL transaction/blob-write cost, not client heap churn.

### 12.4 Lock scope correction

The writer commit coordinator uses a dedicated CBLDatabase connection and `dbWriteMu` to serialize transactions across database handles. Holding the engine's primary-handle mutex throughout the entire commit unnecessarily blocked independent reads and admission of other writers. The commit path now holds the engine state mutex only long enough to update its batch statistic, then uses `dbWriteMu` for the transaction. A concurrency regression test exercises stable reads while batched writes commit.

The primary CBLDatabase handle remains serialized: LiteCore's underlying database objects are not safe for concurrent calls on the same instance. Further concurrency should use independent CBLDatabase connections, not an unsafe RWMutex around one handle.


## 13. Commit-lock benchmark follow-up

Run [49990416421](https://github.com/zharia/v-sftp/actions/runs/49990416421) validates the narrowed commit lock and the packet allocator. Core CI, race-check, integration, FUSE, end-to-end, package, container and Kubernetes acceptance passed.

This runner was materially noisier than the prior batch. The same-run results still show large-transfer upload close to OpenSSH and download roughly 13–20% behind, but metadata and random/append latencies varied substantially across repeats. The benchmark-only Full Sync-off run was materially faster in this batch (roughly 50–60% on metadata and several-fold on small writes), while remaining slower than OpenSSH. The earlier batch measured a smaller Full Sync delta. This variation is why a single percentage should not be treated as a stable constant.

The next batch records per-server commit coordinator statistics: total commit batches, total writers committed, and maximum writers per batch, labelled by benchmark case. This will determine whether concurrent-upload throughput is limited by ineffective batching (batch size near one) or by the cost of each CBL batch itself. No further batch-window tuning will be made until those measurements are available.

## 14. Process-isolated profile and Full Sync results

Run [49991209680](https://github.com/zharia/v-sftp/actions/runs/49991209680) completed successfully on commit `1f7d644dc5b32e40b8eab082e3270a5f4f055dce`. The artifact includes paired SFTP output, process-isolated server/client allocation profiles, CPU profiles, storage microbenchmarks, Full Sync comparison and per-case commit coordinator statistics.

### 14.1 Corrected allocation attribution

The earlier headline that a 16 MiB upload allocated roughly 60 MB/op is no longer representative of this revision.

- 16 MiB upload: v-sftp allocates approximately 156–161 KB/op, versus 157–166 KB/op for OpenSSH. Allocation volume is now essentially at parity.
- 16 MiB download: v-sftp allocates approximately 43.4–44.2 MB/op, versus 43.3–44.2 MB/op for OpenSSH. This is also essentially at parity.
- The isolated client download profile attributes most allocation volume to `github.com/pkg/sftp.recvPacket` and `golang.org/x/crypto/ssh.(*transport).readPacket`, not to the Couchbase adapter.
- The isolated server download profile attributes the largest allocations to the SFTP allocator, SSH transport packet reads and the initial chunk-buffer pool population. Adapter `ReadChunk` allocation is comparatively small.
- The upload server profile is dominated by SSH transport packet reads (about 72% of sampled allocation space) and initial chunk-buffer pool population (about 20%). The writer's flush/publish path accounts for only a small fraction of total allocated bytes.

Consequently, the old large upload allocation figure must not be used to characterise the current implementation. The remaining download allocation volume is largely in the Go SSH/SFTP transport stack and is also present in the OpenSSH client comparison.

### 14.2 Current paired throughput and latency

| Workload | v-sftp | OpenSSH |
|---|---:|---:|
| 1 MiB upload | 193–206 MB/s | 271–359 MB/s |
| 1 MiB download | 491–498 MB/s | 964–1,007 MB/s |
| 16 MiB upload | 216–238 MB/s | 272–359 MB/s |
| 16 MiB download | 895–1,010 MB/s | 951–1,183 MB/s |
| Metadata lifecycle | 1.53–1.68 ms | 0.31–0.35 ms |
| Random-offset write | 1.02–1.05 ms | 0.158–0.185 ms |
| Append | 0.75–0.79 ms | 0.147–0.169 ms |
| Concurrent upload | 41.1–45.3 MB/s | 164–282 MB/s |

Large sequential downloads are now close to the OpenSSH baseline; uploads remain 15–35% slower depending on the run. Metadata and small-write operations remain roughly 4–7 times slower. Concurrent upload remains roughly 4–6 times slower.

The storage microbenchmarks isolate the filesystem backend from SFTP: 1 MiB storage writes reach about 488–511 MB/s, and cached 1 MiB reads about 34–37 GB/s. The SFTP performance gap is therefore not explained by raw sequential blob throughput alone. It is concentrated in per-file metadata/commit latency and concurrent commit throughput.

### 14.3 Full Sync is a contributor, not the principal cause

The paired benchmark-only comparison measured Full Sync disabled at approximately:
- Metadata lifecycle: 1.17–1.22 ms, versus 1.53–1.68 ms with Full Sync enabled.
- Random-offset write: 0.83–0.87 ms, versus 1.02–1.05 ms.
- Append: 0.55–0.58 ms, versus 0.75–0.79 ms.
- Concurrent upload: 42.6–48.2 MB/s, versus 41.1–45.3 MB/s.

Disabling Full Sync reduces small metadata/write latency by roughly 20–27%, but barely changes concurrent upload. It does not explain the remaining concurrency gap. Production Full Sync remains enabled because the experiment does not establish an equivalent crash/power-loss durability contract.

### 14.4 Commit batching after the pool expansion

The earlier four-handle run reached batches of only two, even with a 4 ms collection window. That result did not establish whether the coalescing delay was useful because the connection pool itself capped concurrent writer preparation.

The corrected run [49997670570](https://github.com/zharia/v-sftp/actions/runs/49997670570) used 16 independent writer handles and the 4 ms window. Commit statistics now show:
- At 8 concurrent clients, maximum batch size reached 8.
- At 16 concurrent clients, maximum batch size reached 16.
- Single-writer cases remain batch size one.

The coordinator is now batching as configured. It is no longer the principal explanation for the concurrent-upload deficit. The 4 ms window remains in the current branch pending the next paired run after the namespace redesign; it must be judged on both throughput and latency.

### 14.5 Architectural conclusions from the profiles

1. The earlier per-chunk blob amplification has been substantially corrected. Upload allocation volume is no longer the dominant issue.
2. The high download allocation figure is principally SFTP/SSH packet handling and is also present in the OpenSSH client comparison.
3. Full Sync has a measurable cost for small durable operations, but disabling it barely changes concurrent-upload throughput. Production durability remains enabled.
4. The commit coordinator's batching problem was real on the four-handle configuration. The corrected sixteen-handle run now reaches batches of 8 and 16 for 8- and 16-client workloads respectively.
5. The dominant remaining server allocation hotspot was directory namespace resolution: whole-directory JSON map decoding and cgo copies. Section 15 records the measured profile and the replacement with indexed per-child documents and Fleece lookups.

## 15. Corrected concurrent benchmark and namespace profile

Run [49997670570](https://github.com/zharia/v-sftp/actions/runs/49997670570) completed successfully on the 16-handle, 4 ms batching revision. The benchmark exercised 8 and 16 concurrent SFTP clients and captured server/client CPU and allocation profiles, commit-batch statistics, and a Full Sync comparison.

### 15.1 Paired performance results

| Workload | v-sftp | OpenSSH |
|---|---:|---:|
| 1 MiB upload | 183–199 MB/s | 250–330 MB/s |
| 1 MiB download | 470–477 MB/s | 580–638 MB/s |
| 16 MiB upload | 202–226 MB/s | 258–331 MB/s |
| 16 MiB download | 829–942 MB/s | 813–1,118 MB/s |
| Metadata lifecycle | 1.77–1.95 ms | 0.326–0.377 ms |
| Random-offset write | 1.18–1.23 ms | 0.165–0.193 ms |
| Append | 0.81–0.91 ms | 0.153–0.190 ms |
| Concurrent upload, 8 clients | 61.8–62.0 MB/s | 436–569 MB/s |
| Concurrent upload, 16 clients | 108–110 MB/s | 375–434 MB/s |

Large sequential downloads are competitive. Uploads remain slower, while metadata and small-write operations are about 5–7 times slower. Concurrent upload remains roughly 4–9 times slower depending on client count. This is not an acceptable production result.

### 15.2 Full Sync comparison

Disabling Full Sync in the disposable benchmark database reduced metadata lifecycle latency to 1.26–1.32 ms, random-offset writes to 0.94–0.99 ms, and append to 0.60–0.64 ms. Concurrent upload barely changed: approximately 63 MB/s at 8 clients and 110–114 MB/s at 16 clients.

Full Sync therefore contributes to per-operation durability latency, but it is not the principal cause of the concurrency deficit. Production Full Sync remains enabled; no durability guarantee has been weakened.

### 15.3 What the server profile actually shows

The concurrent server allocation profile sampled approximately 396 MB of allocation space:
- reflect.mapassign_faststr0: 32.3%.
- Couchbase bridge C.GoBytes: 15.8%.
- encoding/json literal decoding: 12.5%.
- Filesystem.getFrom: 69.2% cumulative allocation attribution.
- Filesystem.BeginWrite: 32.8% cumulative allocation attribution.

The CPU profile also places 34.7% of sampled CPU time in runtime.cgocall, with substantial time in JSON validation/unquoting. The commit coordinator is now building batches of 8 and 16; its batching is not the dominant allocation hotspot.

The underlying namespace design was the real defect: every file lookup decoded a directory document containing the entire Children map, and each create/rename/delete rewrote that growing map. This made the hot path proportional to directory size and produced repeated cgo copies plus Go JSON map allocations.

### 15.4 Namespace architecture correction

The implementation now introduces compact, deterministic per-child fsentry documents, indexed by type, account and parentId:
- Path resolution obtains a child ID directly from Couchbase Lite Fleece properties, avoiding JSON serialisation and Go decoding of the full parent map.
- Directory listing uses an indexed SQL++ query over entry documents.
- Create, remove, rename and writer publication update the relevant entry document rather than growing the parent Children map.
- Recover migrates legacy inline child maps into entry documents and clears the old map while preserving node IDs and names.
- Legacy-map fallback remains for compatibility during migration.

The change preserves atomicity: entry documents and node/parent metadata are updated within the same Couchbase Lite transaction. The new regression test verifies legacy migration, listing, create, rename and remove. Core unit tests, the storage race check, storage recovery integration, SFTP protocol integration and real OpenSSH interoperability passed on the current revision.

The next paired benchmark must determine whether this removes the measured directory-size cost. No performance gain is claimed until that run completes. It must also check directory listing cost, large-directory migration time, and concurrent create/delete/rename correctness.

### 15.5 Recovery lifecycle

The server previously called the full filesystem recovery walk for every authenticated SFTP session. That made connection establishment proportional to the account's namespace size and allowed concurrent clients to repeat the same scan.

The production session path now calls RecoverOnce:
- Recovery is serialised per account within the Engine.
- The first session after process startup performs the complete recovery/migration.
- Subsequent sessions for that account reuse the successful result and do not rescan.
- A failed recovery is not cached; the next session can retry.
- The explicit Recover method remains available for maintenance and tests.
- A concurrent-session regression test verifies single execution and confirms explicit recovery still reclaims expired writer state.

A process restart resets the per-engine recovery state, so crash recovery still runs after restart. This change removes redundant login work without weakening durability or deleting recovery capability.

### 15.6 Larger contiguous blob-write batches

The concurrent server profile has shifted away from JSON decoding and toward native Couchbase Lite calls. The isolated upload CPU profile attributes about 22% of sampled CPU time to BlobWriter.Write. The writer already coalesces adjacent 32 KiB chunks, but the stream buffer capped each native write at 1 MiB.

The stream path now uses a size-classed buffer: 1 MiB for ordinary runs and up to 4 MiB for large contiguous runs. A 16 MiB sequential extent therefore requires four native blob-writer write calls instead of sixteen. Small writes retain the 1 MiB pool and do not inherit the larger buffer's clearing cost. This is an optimisation hypothesis, not yet a claimed speedup; the next paired benchmark measures it.


## 16. Unified account persistence and cross-writer blob batching

### 16.1 Account/authentication storage is now Couchbase Lite-native

The remaining SQL account store has been removed from the daemon. Account records, filesystem nodes, directory-entry documents and payload blobs now share the Engine's primary Couchbase Lite database handle, process lock and transaction coordinator. There is no second account database connection and no SQL runtime path.

The account data model is:
- `account::user::<id>`: account document, including bcrypt hash and/or OpenSSH public key.
- `account::username::<sha256(username)>`: deterministic username-to-ID index.
- `account::sequence`: monotonic next ID plus a sorted inventory of existing account IDs.

Account creation, username uniqueness, account document publication and sequence/index updates occur in one Couchbase Lite transaction. Import preserves legacy numeric IDs, so account-scoped filesystem roots remain associated with the same users. The sorted ID inventory avoids scanning the numeric ID range when legacy SQL databases contain gaps; inventory traversal is proportional to the number of actual accounts rather than the highest historical ID.

The one-time `v-sftp-migrate-accounts` utility is deliberately isolated from the daemon. It reads legacy SQLite or PostgreSQL rows, preserving IDs, usernames, display/group names, bcrypt hashes, public keys, permissions, disabled flags and creation timestamps. Re-importing identical records is idempotent; conflicting IDs or usernames fail closed. The source database is never modified. SQLite and PostgreSQL drivers are linked into this migration utility, not the v-sftp server.

The account-store tests cover transactional ID allocation under concurrent creates, duplicate usernames, sparse imported IDs, restart persistence, credential preservation and idempotent import. The cold backup/restore regression now verifies that account documents rewind together with filesystem metadata, blobs and host identity. Container and disposable Kubernetes acceptance also create accounts and verify persistence across restart/restore.

### 16.2 Shared blob batching across independent writers

The writer commit coordinator now coalesces dirty chunks from multiple independent file writers into a shared Couchbase Lite blob. Each file retains its own extent metadata and blob offset, while the shared blob is retained by each published file document. The regression test uses sixteen independent writer connections and verifies:
- every file's bytes survive commit and readback;
- extents have distinct offsets into the shared blob;
- the files actually reference the same shared blob rather than creating one blob per writer.

This addresses repeated blob creation for concurrent small uploads. It is a correctness and allocation-reduction hypothesis, not a measured throughput claim. The shared-blob path and the larger contiguous per-writer blob buffers have not yet received a fresh paired SFTP/OpenSSH benchmark on the current revision.

### 16.3 Current implementation acceptance

Commit `097edf766796c61920d25db19c4dbdb822d98981` passed all eight repository-hosted acceptance workflows:
- Core CI, including unit tests, Couchbase storage race checks, vet, full package compilation and benchmark-harness compilation: [#50022745808](https://github.com/zharia/v-sftp/actions/runs/50022745808).
- SFTP integration: [#50022746128](https://github.com/zharia/v-sftp/actions/runs/50022746128).
- End-to-end/OpenSSH interoperability: [#50022745445](https://github.com/zharia/v-sftp/actions/runs/50022745445).
- Kernel-mounted FUSE: [#50022745428](https://github.com/zharia/v-sftp/actions/runs/50022745428).
- Container deployment and account persistence across restart: [#50022745635](https://github.com/zharia/v-sftp/actions/runs/50022745635).
- Kubernetes manifest validation: [#50022745860](https://github.com/zharia/v-sftp/actions/runs/50022745860).
- Live Kubernetes PVC backup/restore with account and host-key verification: [#50022745535](https://github.com/zharia/v-sftp/actions/runs/50022745535).
- Debian package and manual-page validation, including the migration utility and DSN non-disclosure check: [#50022745505](https://github.com/zharia/v-sftp/actions/runs/50022745505).

### 16.4 Remaining performance evidence

No full benchmark run exists for commit `097edf766796c61920d25db19c4dbdb822d98981`. Core CI compiled the full benchmark harness, but compilation is not execution. The branch-specific performance workflow did not produce a run from its push trigger; the current-head benchmark batch therefore still requires a manual GitHub Actions dispatch with `workstream/storage-adapter` selected.

The next batch must repeat the paired OpenSSH/v-sftp workloads, include 8- and 16-client concurrent uploads, small-file and metadata operations, random-offset writes, append, directory listing, Full Sync comparison, CPU/allocation profiles and commit/blob-batch statistics. Do not claim the shared-blob or namespace changes improved throughput until the raw artifact is inspected. Production-host/CSI restore and production-hardware capacity/soak acceptance remain separate external gates.


## 17. Paired benchmark results after unified account persistence and blob batching

The full SFTP/OpenSSH batch completed successfully on 2026-12-17 in [workflow #50023866321](https://github.com/zharia/v-sftp/actions/runs/50023866321), commit `4c1daaf887c3b12e2bf0fe1932b04f551d7a6c83`. The runner was Ubuntu 24.04 on an AMD EPYC 9V74 virtual machine (4 vCPU, 15 GiB RAM), Go 1.25.0 and Couchbase Lite C 4.1.3. Three 300 ms samples were collected at CPU settings 1 and 2. The workflow artifact retains the complete raw samples and profiles.

The result confirms that contiguous large writes are no longer the primary problem: 16 MiB uploads reached 152–160 MB/s, effectively matching OpenSSH at 151–156 MB/s. 16 MiB downloads reached 564–592 MB/s versus 629–683 MB/s for OpenSSH (roughly 10–13% lower).

Small-file and metadata costs remain materially worse:
- 4 KiB upload: 0.70 / 0.43 MB/s versus 6.17 / 6.65 MB/s.
- 64 KiB upload: 23.69 / 23.33 MB/s versus 99.04 / 88.37 MB/s.
- Metadata lifecycle: 2.68 / 5.12 ms versus 0.50 / 0.54 ms.
- Random-offset overwrite: 2.02 / 1.89 ms versus 0.22 / 0.25 ms.
- Append: 1.18 / 1.23 ms versus 0.21 / 0.24 ms.
- Concurrent upload: 61 / 146 MB/s versus 329 / 272 MB/s with eight / sixteen clients.

Compared with the earlier recorded baseline, metadata lifecycle improved from 7.41 ms to 2.68 ms on CPU=1, random-offset writes from 4.99 ms to 2.02 ms, append from 4.88 ms to 1.18 ms, and large downloads from 440 MB/s to 564 MB/s. These are directional cross-run improvements, not controlled A/B measurements: runner conditions and benchmark harness revisions may differ.

The server profiles point to the next bottleneck:
- Concurrent-upload CPU shows `runtime.cgocall` at 62.9% of sampled CPU; `BlobWriter.Write` is 24.2% cumulative and SFTP `openWriter` 22.6%.
- Metadata CPU shows 42.9% `runtime.cgocall`, 14.3% `Syscall6` and a smaller `reflect.maplen` signal.
- Concurrent allocation is led by SSH packet decoding (66.4%), SFTP allocator pages (10.0%) and chunk-buffer pooling (9.2%).

The profiles are short diagnostic captures, not stable production attribution. The evidence suggests reducing CGo crossings and repeated document fetches on the open/write/metadata path, with typed Fleece or combined native operations considered only where profiles demonstrate fewer calls/copies. A no-Full-Sync diagnostic improved some operations inconsistently and did not close the gap; Full Sync remains the runtime durability policy. The next benchmark revision should add small sequential uploads to the Full Sync isolation matrix.


## 18. Remove duplicate SFTP writer-open metadata lookup

The paired benchmark identified metadata and small-file open/close costs as the dominant remaining gap. Inspection of `SftpHandler.openWriter` found a redundant preflight: it called `Filesystem.Stat` to determine whether the path existed, then called `BeginWrite`, which independently resolved the parent, looked up the child and loaded the node. This duplicated path-resolution and document-fetch work and introduced a check-then-create race.

The storage contract now includes `WriteOptions.RequireExisting`. The SFTP adapter passes `RequireExisting: !flags.Creat`, `PreserveExisting: !flags.Trunc` and the existing atomic `Exclusive` intent directly to `BeginWrite`. The Couchbase adapter enforces the missing-path condition while it owns the writer-open lookup, so there is one authoritative existence check. Other storage callers retain the old default create-capable behaviour.

Regression coverage verifies that opening a missing path without create fails with `os.ErrNotExist`, an existing path opens and preserves its content, exclusive create against an existing path fails with `os.ErrExist`, and the SFTP protocol does not create a missing file when `O_CREATE` is absent.

Core CI, race detection, storage integration, OpenSSH interoperability, FUSE, package, container and Kubernetes manifest acceptance passed on commit `320dac577c572bf49a893b256d8f305f793fb6d3`. The live Kubernetes PVC backup/restore workflow also passed on that commit. A fresh paired benchmark is now being triggered; the expected effect must be measured rather than inferred from the reduced call path.


## 19. Writer-open optimisation benchmark result and remaining namespace cost

The follow-up paired run completed successfully in [workflow #50028102782](https://github.com/zharia/v-sftp/actions/runs/50028102782) on commit `997bab821ce02a93e4450c445d3c699a2a3f8875`. It ran on Ubuntu 24.04 / AMD EPYC 7763 (4 vCPU), Go 1.25.0 and Couchbase Lite C 4.1.3. All eight acceptance workflows also passed on that commit.

The no-Stat writer-open path is now validated end-to-end. In the paired run, 4 KiB upload reached 3.25–3.28 MB/s versus 7.47–7.92 MB/s OpenSSH (2.3–2.4× latency gap); 64 KiB reached 41.92–42.90 MB/s versus 80.03–84.08 MB/s (1.9–2.0×). Metadata lifecycle remained 3.08–3.19 ms versus 0.76–0.80 ms (about 4×), random-offset overwrite 2.11–2.13 ms versus 0.34–0.37 ms (5.8–6.2×), and append 1.33–1.36 ms versus 0.34–0.37 ms (3.7–3.9×).

The separate no-Full-Sync diagnostics measured only about 0.3–0.4 ms of Full Sync cost on 4 KiB and 64 KiB writes. Metadata improved by roughly 1.4× without Full Sync, while random-offset and append improved by about 1.2× and 1.35× respectively. The default Full Sync policy therefore remains justified; the residual gap is not simply a durability switch.

The storage-only namespace benchmark is about 2.0 ms for create/write/stat/rename/remove, close to the SFTP metadata lifecycle's 3.1 ms. The next optimisation should therefore target the Couchbase namespace path itself, particularly repeated `GetEntryID` / `GetJSON` / `PutJSON` / `Delete` and transaction boundaries. The short CPU profiles still show material `runtime.cgocall` and syscall cost, but profile sample sizes are limited and must not be treated as production attribution. Prefer a combined native lookup or typed Fleece access only if it reduces measured crossings/copies without weakening transactional correctness or cache invalidation.


## 17. Current-head benchmark reassessment (2026-12-17)

The latest paired run is [SFTP performance benchmark batch #50032500831](https://github.com/zharia/v-sftp/actions/runs/50032500831), commit `6dff6a998ddd3376f31ba73b71986a06f306af0f`. Raw samples and profiles are retained in artifact [`sftp-benchmarks-6dff6a998ddd3376f31ba73b71986a06f306af0f`](https://github.com/zharia/v-sftp/actions/runs/50032500831), artifact ID 17104619268.

The paired environment was Ubuntu 24.04, Intel Xeon 6975P-C (4 vCPU, 15 GiB RAM), Go 1.25.0 and Couchbase Lite C 4.1.3. The same Go SFTP client and operation sequence were run against v-sftp and OpenSSH/internal-sftp over loopback TCP, with three samples at CPU settings 1 and 2.

### 17.1 Current paired results

Median throughput in MB/s; values are CPU=1 / CPU=2.

| Workload | v-sftp | OpenSSH |
|---|---:|---:|
| Upload 4 KiB | 5.74 / 5.54 | 19.34 / 17.91 |
| Upload 64 KiB | 70.96 / 68.39 | 217.09 / 164.13 |
| Upload 1 MiB | 201.07 / 189.92 | 340.89 / 257.16 |
| Upload 16 MiB | 220.79 / 205.78 | 332.11 / 268.53 |
| Download 4 KiB | 12.10 / 11.13 | 16.36 / 16.38 |
| Download 64 KiB | 150.29 / 136.80 | 203.49 / 172.13 |
| Download 1 MiB | 493.88 / 490.93 | 594.81 / 581.49 |
| Download 16 MiB | 841.61 / 945.30 | 907.57 / 1,107.03 |

| Operation | v-sftp latency (ms) | OpenSSH latency (ms) |
|---|---:|---:|
| Metadata lifecycle | 1.688 / 1.768 | 0.338 / 0.328 |
| Random-offset overwrite | 1.245 / 1.287 | 0.171 / 0.169 |
| Append | 0.758 / 0.798 | 0.181 / 0.164 |

The latest run confirms strong large sequential read throughput, but does not establish parity: 16 MiB downloads were 841.61 / 945.30 MB/s versus 907.57 / 1,107.03 MB/s. Upload throughput remains materially behind OpenSSH at every tested size. Metadata, random-offset writes and append remain approximately 5×, 7× and 4–5× slower respectively. Concurrent-upload throughput is particularly variable (72.05 / 211.44 MB/s for v-sftp versus 556.87 / 455.20 MB/s for OpenSSH); do not treat these short-run medians as production capacity estimates.

### 17.2 Combined native lookup result

The isolated Couchbase Lite entry/node lookup benchmark compares the two-call and combined-call paths:

- Two CGo calls: approximately 6.03 µs, 2,144 B/op and 8 allocations/op.
- Combined CGo call: approximately 5.73 µs, 1,120 B/op and 6 allocations/op.

This reduces allocation bytes by approximately 48% and isolated lookup latency by approximately 5%. The effect is real within the microbenchmark, but the operation is only one part of the complete SFTP path; no end-to-end speedup should be attributed to it without a controlled paired A/B run.

### 17.3 Current profiling signals

The short concurrent server CPU capture attributed 53.2% of sampled CPU to `runtime.cgocall` and 12.8% to `Syscall6`. The concurrent allocation capture attributed 68.5% of allocation space to SSH transport packet reads, 9.7% to the SFTP allocator and 7.0% to the storage chunk-buffer pool. The CPU sample lasted approximately half a second, so these percentages are diagnostic clues, not production-wide attribution.

The next optimisation work should therefore distinguish:

1. Couchbase Lite boundary costs: reduce CGo crossings and document/blob calls only where a paired workload shows a material gain, while retaining atomic publication, revision checks, recovery and cache correctness.
2. SSH/SFTP transport allocations: the transport packet reader dominates the captured allocation profile. Storage adapter changes alone cannot eliminate this cost; transport work must preserve SSH security and OpenSSH interoperability.
3. Small durable operations: Full Sync isolation improves selected small-file and metadata results, but concurrent throughput changes little. Full Sync remains enabled; the diagnostic does not prove equivalent crash/power-loss durability.

### 17.4 Current CI acceptance

All nine push-triggered workflows passed on the benchmark commit: core CI, storage/SFTP integration, OpenSSH end-to-end interoperability, container deployment/restart, Kubernetes manifest validation and image build, live Kubernetes backup/restore, kernel-mounted FUSE, package/manual-page validation, and the benchmark batch itself. Individual run links and step-level scope are recorded in [BENCHMARKS.md](../BENCHMARKS.md#206-acceptance-matrix-for-the-benchmark-commit).

These are hosted acceptance results. Production-host/CSI restore, production hardware capacity and sustained soak testing remain external release gates.


### 17.5 Directory-listing native-fetch result (2026-12-17)

The 256-entry paired storage benchmark on `e1412ccd723d8f87d91402ef3457020ab3cb45d2` shows that moving the per-child document fetch into C is not yet a latency optimisation. The native path records approximately 3.83 / 3.77 ms at CPU 1 / CPU 2, against 3.64 / 3.52 ms for the former Go per-child fetch. It does reduce allocated bytes by approximately 17.3% and allocation count by 12.9%, but costs approximately 5.3–7.1% in median latency.

At the SFTP layer, v-sftp directory listing measures approximately 4.81 / 4.82 ms, versus OpenSSH at 0.89 / 0.93 ms. The workload is loopback on a hosted four-vCPU runner; it is useful for paired diagnosis, not for projecting production capacity.

A follow-up candidate is now implemented in commit `7c960e9507cadd3c39d2907134a5cde28a243ec5`: the native C path emits only fields consumed by `storage.Metadata`, avoiding full-document JSON serialisation of chunks, extents and writer state. A regression test checks listed file and directory metadata against `Stat`. Its paired benchmark completed successfully in [workflow #50042181334](https://github.com/zharia/v-sftp/actions/runs/50042181334). The metadata-only projection improves both latency and allocations; the exact results and follow-on bottlenecks are recorded below.


### 17.6 Metadata-only projection and current profiling evidence

The metadata-only native projection was benchmarked in [workflow #50042181334](https://github.com/zharia/v-sftp/actions/runs/50042181334), commit `d7e662031bd74d13cefaecc8db6ebfef588417d9`, on Ubuntu 24.04 / AMD EPYC 9V74 (4 vCPU), Go 1.25.0 and Couchbase Lite C 4.1.3. Five samples per CPU setting on the 256-entry fixture produced:

- Native metadata projection: 4.054 ms (CPU 1), 3.958 ms (CPU 2), 461.6 KB/op, 3,892 allocations/op.
- Go per-child document fetch: 4.258 ms (CPU 1), 4.111 ms (CPU 2), 736.0 KB/op, 5,939–5,940 allocations/op.

The native projection is 4.8% faster at CPU 1 and 3.7% faster at CPU 2, with approximately 37.3% fewer allocated bytes and 34.5% fewer allocations. Retain this implementation. Its correctness test compares the metadata returned by List with Stat for both files and directories.

The protocol-level directory listing still measures 5.080 / 5.143 ms for v-sftp against 1.591 / 1.665 ms for OpenSSH (CPU 1 / CPU 2), approximately 3.2× slower. Allocation counts are slightly lower for v-sftp (1,086 vs 1,092), so this gap is not an allocation-count problem. Continue by tracing the full SFTP READDIR path: storage transaction/lookup count, per-entry metadata conversion, response packet assembly and request dispatch. Avoid assuming the microbenchmark's 4% gain translates directly to SFTP-level latency.

The current concurrent allocation profile attributes approximately 68.5% to SSH transport packet reads, 9.9% to the SFTP allocator and 7.9% to the storage chunk-buffer pool. The upload profile attributes approximately 67.9% to SSH packet reads, 18.1% to the chunk-buffer pool and 9.1% to dirty-chunk flush batching. Profiles are short captures and must not be presented as stable production-wide proportions. They nevertheless identify two concrete follow-ups: inspect SSH packet-read allocation reuse without changing cryptographic/protocol semantics, and inspect chunk-buffer allocation/pooling and dirty-chunk batch sizing under upload load. Full Sync remains enabled in supported operation.

The benchmark batch, core CI, storage contract/recovery integration and SFTP protocol/disconnect integration all passed. Benchmark artifact: `sftp-benchmarks-d7e662031bd74d13cefaecc8db6ebfef588417d9` (ID 17110636564).


### 17.7 Rejected 16 MiB staging tier

The 16 MiB pool-tier experiment in [workflow #50044189625](https://github.com/zharia/v-sftp/actions/runs/50044189625) remains unproven and was reverted pending a paired comparison. A 16 MiB-capacity pool buffer does permit `flushDirtyChunksBatch` to accumulate a larger buffer and issue a larger `BlobWriter.Write`; the 4 MiB expression bounds only the fallback allocation when the pooled capacity is insufficient. The profile attributed 49,152 KiB (37.34%) of allocation space to the XL pool constructor, while the single-run upload throughput varied widely (53.13–144.71 MB/s at CPU 1). Since the workflow had no matched 4 MiB baseline, it cannot establish a performance win or loss. The XL pool was removed in commit `736618d30635da39a2cedbbe1a42c8bf1ec82a58` pending a proper A/B.

Do not repeat this experiment without a matched baseline. A valid future test must compare the existing 4 MiB and candidate 16 MiB staging tiers under identical SFTP transfer conditions in one workflow, record actual native blob-write call counts and sizes, and preserve the maximum coalesced-run semantics. The profile's 46.73% SSH transport packet-read allocation share remains a separate high-priority target. Full Sync remains enabled for supported operation.


## 18. Sparse-read indexing and active-writer registry audit (2026-12-17)

### 18.1 Sparse committed-reader lookup

The committed-reader ReadAt path previously called nextStoredChunk whenever it encountered a hole. That helper scanned every populated entry in the chunk map to find the next stored chunk. A read crossing multiple sparse holes could therefore repeat an O(populated-chunks) map scan for each hole.

Committed readers now build a sorted immutable chunk-index slice once when the document snapshot is opened. Hole traversal uses binary search over that index and the already sorted blob extents. The mutable writer path retains the map-based helper because its dirty/chunk maps change during the writer lifetime. The index is snapshot-scoped and does not alter blob offsets, extents, zero-fill semantics, or reader revision consistency.

A focused unit test verifies sorted chunk ordering and selection of the next chunk/extent. This is an algorithmic reduction in lookup work; no throughput claim is made until a sparse-read benchmark is run on the same runner before and after the change.

### 18.2 Active-writer registry synchronization

An integration audit found direct reads and mutations of Engine.writers in recovery, remove and rename paths that were not consistently protected by Engine.mu. Writer registration, shutdown snapshots and writer release already used that mutex, so the unguarded paths could race with writer close/release under concurrent SFTP sessions.

The registry reads in recovery/remove and the registry mutations in rename execute inside Engine.transact, which already holds Engine.mu for the full database transaction. They therefore access the map under that existing lock; they must not reacquire Engine.mu. An initial attempt to add nested locking caused a reproducible deadlock in Rename and was removed after CI exposed it. Writer registration and release outside transactions continue to acquire Engine.mu. A concurrent recovery/writer-close regression test exercises the lifecycle boundary. The core race detector remains the acceptance gate.

### 18.3 SSH packet allocation finding

The allocation profile's golang.org/x/crypto/ssh transport readPacket allocation is not a simple reusable scratch buffer. In x/crypto v0.43.0, connectionState.readPacket copies the decrypted packet into a fresh slice because the packet cipher may return memory backed by an internal buffer that is overwritten by the next packet. v-sftp dispatches SFTP requests to worker goroutines, so returning that storage to a pool before all packet consumers finish would create packet corruption and a cross-request data race.

The SFTP server already enables sftp.WithRSAllocator(). That allocator reuses SFTP packet-decoding pages, but it cannot remove the SSH transport's ownership copy. Do not patch or fork x/crypto merely to suppress this allocation. A viable future optimisation would need an explicit packet-lifetime/ownership API or synchronous transport-consumer design, plus race, rekey, disconnect and OpenSSH interoperability tests. Preserve the current secure copy until such a design exists.

### 18.4 Other integration observations

- ListChildrenWithNodes compiles a Couchbase Lite query for each directory listing and serialises result rows to JSON before Go decodes them. Query reuse or a typed native result path may reduce work, but requires a separate API/lifetime assessment and a paired directory-listing benchmark.
- The directory-entry cache is bounded at 65,536 entries and reset wholesale at the limit. This bounds memory but can cause a cache cold-start under high namespace churn; consider a bounded eviction policy only if workload profiles show repeated reset churn.
- Engine.Close does not maintain an explicit registry of outstanding committed readers. SFTP request teardown normally closes handles, but shutdown with leaked/outstanding readers deserves a dedicated lifecycle test before changing ownership or close semantics.
- The native directory query currently interpolates account and parent identifiers into its query string. Those values are internally generated (numeric account IDs and generated node IDs), but parameter binding would be a stronger invariant if supported by the pinned Couchbase Lite C API.
- Full Sync remains enabled in production. No optimisation in this audit changes that durability setting.


### 18.5 CI-discovered lock-order correction (2026-12-17)

The first registry-synchronisation implementation incorrectly reacquired Engine.mu from inside Engine.transact callbacks. Engine.transact already owns Engine.mu across its callback, so Rename deadlocked immediately; recovery and remove had the same latent problem through the helper. CI caught this as a timeout in TestOpenWriterFollowsRename and in the SFTP rename/disconnect integration path. The nested lock/helper was removed. Registry accesses inside transaction callbacks now rely on the transaction's existing Engine.mu ownership; registration/release outside transactions retain their explicit locking. The fix is being rerun through the full acceptance matrix and race detector before it is considered complete.


## 19. Evaluation scope correction: Couchbase Lite versus filesystem-backed SFTP

The decision under evaluation is Couchbase Lite-backed v-sftp versus conventional SFTP backed by the local filesystem, represented by OpenSSH `internal-sftp`. This is not a database-engine bake-off; alternative database backends are outside the current workstream. The purpose is to establish whether Couchbase Lite provides sufficient operational and correctness value to justify its measured cost relative to the simpler filesystem-backed SFTP reference.

Accordingly, further optimisation work must be driven by paired end-to-end SFTP measurements against OpenSSH on the same runner and with identical workloads. Storage microbenchmarks are diagnostic evidence only. Preserve Full Sync for the supported Couchbase Lite configuration, and report any no-Full-Sync run strictly as a durability-cost diagnostic. Compare correctness, recovery, interoperability, throughput, latency, CPU, memory and allocation behaviour as distinct dimensions.

As of 2026-12-17, core CI, storage/recovery and SFTP protocol integration, OpenSSH interoperability, container acceptance, Kubernetes manifest/live backup-restore acceptance, FUSE acceptance and package validation all pass on code commit `7256048ad7708f82a3934555a777d6619abaffd0` (workflow IDs 50050594818, 50050594876, 50050594776, 50050594875, 50050594773, 50050594839, 50050594941 and 50050595012 respectively). The paired benchmark batch #50050610965 is still running on documentation-trigger commit `e63f6dd8d713e29674c7b84b3a9fa368374c62d5`; do not infer performance from its in-progress state.

Next work is therefore limited to: inspect the paired benchmark artifact when complete; use the measured filesystem-versus-Couchbase Lite gaps to choose the next high-value fix; and rerun the same paired workload plus the relevant correctness gates. Do not expand the scope into another database adapter or claim isolated microbenchmark gains as end-to-end wins.


## 20. Paired evaluation: Couchbase Lite versus filesystem-backed SFTP (2026-12-17)

The paired run #50050610965 completed successfully on benchmark commit `e63f6dd8d713e29674c7b84b3a9fa368374c62d5`. It compared v-sftp/Couchbase Lite with OpenSSH `internal-sftp` backed by the local filesystem on the same Ubuntu 24.04 / AMD EPYC 7763 runner, using the same Go SFTP client, loopback transport, payloads and operation sequence. Full Sync remained enabled for the primary Couchbase Lite run. Raw outputs and profiles are in artifact 17117836930.

The result is unambiguous: Couchbase Lite trails the filesystem reference across all transfer sizes, with the greatest deficits in metadata, random-offset writes, append, directory listing and concurrent upload. In particular, metadata lifecycle is approximately 4× slower, random-offset overwrite 6×, append 3.9×, and directory listing 3.3×. 16 MiB download is closest to parity, but still slower. Exact paired values and runner parameters are recorded in [BENCHMARKS.md](../BENCHMARKS.md#22-couchbase-lite-versus-filesystem-backed-sftp-paired-benchmark-2026-12-17).

Full Sync is a measurable contributor, not the whole explanation. Disabling it diagnostically improves 4 KiB and 64 KiB upload throughput by roughly 38–39% and 26–33% respectively, but those results remain below filesystem-backed OpenSSH. Metadata, random-write and append latency also improve, but remain materially behind. Full Sync remains mandatory in supported runtime configuration; no-Full-Sync measurements are diagnostic only.

The short profiles show the native boundary prominently: `runtime.cgocall` accounts for 57.1% of the short metadata CPU sample and 57.7% of concurrent server CPU. Concurrent server allocations are dominated by SSH transport packet reads (70.6%), then SFTP allocator pages (10.7%) and Couchbase chunk buffers (4.5%). Do not conflate SSH transport allocations with database-specific cost, and do not remove the SSH decrypted-packet ownership copy: asynchronous SFTP workers make premature buffer reuse unsafe.

The highest-value next investigation is directory listing. The native implementation recompiles a SQL++ query per listing, executes it, retrieves each node document individually, constructs JSON in C and unmarshals it in Go. A parameterised prepared-query/cache or typed native result path is a plausible optimisation, but must be evaluated for CBL query lifetime, thread-safety, close semantics and correctness. The native metadata projection is already a modest improvement (about 5–7% latency and 37% fewer bytes allocated than Go per-child fetch), but the SFTP-level listing remains 3.3× slower than OpenSSH. Do not treat the microbenchmark gain as an end-to-end result.

The sparse chunk-index benchmark step passed but its output was not included in artifact 17117836930; the workflow artifact list has since been corrected. There is therefore no retained measurement supporting a sparse-read performance claim yet.

The benchmark batch passed. On the subsequent workflow head `912f7262a87336b008d0a5428332cb3fa1bb6c7f`, storage/recovery and SFTP protocol integration, OpenSSH interoperability and container acceptance passed; core, FUSE, package and Kubernetes workflows were still pending/running at the time of this audit. Recheck their final status before asserting a full acceptance pass.


## 21. Prepared directory-query reuse candidate

The paired run exposed a 3.3× SFTP directory-list latency deficit against filesystem-backed OpenSSH. Source inspection found that both native directory-listing functions compiled SQL++ on every invocation, interpolating account and parent IDs into the query text, then executed and released the query. Couchbase's C API explicitly advises retaining a compiled `CBLQuery` for repeated execution and binding changing values through `CBLQuery_SetParameters` rather than recompiling the query text. See [the CBL 4.1 query API](https://docs.couchbase.com/mobile/4.1.0/couchbase-lite-c/C/html/group__query.html).

A candidate is implemented in commit `b69457948a3b3637d9514de053ee0243df45a473`: each native database handle retains separate compiled query objects for the simple listing and metadata-projection listing. Account and parent are bound on each call. Query objects are released before the database handle closes. This reuse is safe under the current wrapper ownership model because the shared engine database is accessed under `Engine.mu`; parameter rebinding and execution are therefore serialized. The writer database pool does not use this listing path.

A regression test alternates two account/parent combinations through the same cached query, repeats an earlier binding, and checks both the simple listing and metadata-bearing listing results. Core unit tests, storage race checks, vet and compilation passed on test commit `a9e70150840bbcd7295f5a1c73f3f110ff8d0c1c`; storage/recovery and SFTP protocol integration passed, as did OpenSSH interoperability and FUSE acceptance. Container and live Kubernetes acceptance were still running when this audit entry was written.

The paired benchmark [#50056595699](https://github.com/zharia/v-sftp/actions/runs/50056595699) is running against the filesystem-backed OpenSSH reference and includes the prepared-query change. Do not assume a gain: the relevant acceptance criterion is a measurable reduction in end-to-end SFTP directory-list latency without regressions in other operations, correctness or concurrency. The sparse lookup output is now included in the artifact path list as well.

## 22. Prepared-query benchmark review and next bottleneck (2026-12-17)

The prepared-query candidate completed its paired run in [workflow #50056595699](https://github.com/zharia/v-sftp/actions/runs/50056595699), with raw evidence in artifact 17116753723. The same-runner comparison used Ubuntu 24.04, AMD EPYC 9V45 (4 vCPU), Go 1.25.0 and Couchbase Lite C 4.1.3. Full Sync remained enabled for the primary Couchbase Lite measurements.

The end-to-end SFTP directory listing measured 3.80 ms for Couchbase Lite and 1.38 ms for OpenSSH/filesystem (2.8× slower). Metadata lifecycle was 2.08 ms versus 0.41 ms, random-offset overwrite 1.49 ms versus 0.18 ms, and append 0.91 ms versus 0.18 ms. Concurrent upload throughput was 128 MB/s versus 415 MB/s. Small uploads and most download sizes also remained behind the filesystem reference; the 16 MiB upload median favoured Couchbase Lite in this run. Exact pooled medians and payload throughput are in [BENCHMARKS.md section 24](../BENCHMARKS.md#24-prepared-query-paired-benchmark-and-sparse-index-evidence-2026-12-17).

The prepared query and alternating-account/parent regression test pass. However, the new run used a different EPYC model from the previous paired benchmark. The end-to-end listing latency is lower than the earlier run, but this is not a controlled A/B measurement. We therefore retain the query reuse as a correctness-safe implementation change, but do not attribute a quantified percentage gain to it. The remaining 2.8× listing gap is still material.

The sparse-index artifact now contains the previously missing measurement: sorted-index lookup is approximately 14 ns/op versus 29 μs/op for map scanning, zero allocations in both cases. This supports the isolated sparse lookup algorithm, not an end-to-end throughput claim.

The SQL++ self-join experiment was rejected: Couchbase Lite reports a N1QL syntax error for the attempted `JOIN ... ON KEYS` form. It has been removed from the code and benchmark path; the native indexed projection remains the baseline. The next low-cost experiment is a bounded process-local cache of completed directory listings, with no changes to the persistent data model. The cache stores derived snapshots only and is invalidated on namespace and node mutations. An epoch check prevents a listing query that races a mutation from repopulating stale state. The cache is deliberately bounded and globally invalidated on mutation in this first iteration; its benefit must be established by paired warm/cold and end-to-end SFTP measurements.

The upload CPU profile is dominated by native-call and memory-copy costs: `runtime.cgocall` 29.6%, `runtime.memmove` 18.5%, `Syscall6` 14.8% in a short sample. Allocation volume is dominated by SSH packet reads (68.1%), chunk-buffer pool (18.2%) and dirty-chunk flush batching (9.1%). Keep SSH packet ownership semantics intact. Full Sync remains enabled; the no-Full-Sync run is diagnostic only.

All CI workflows completed successfully on documentation head `9fa5e01a91b35267bf702d59a054ba0a785dd9b2`: core, integration, OpenSSH interoperability, FUSE, end-to-end, container, Kubernetes schema/image, live Kubernetes backup/restore and package validation. The paired benchmark job also passed and uploaded its artifact. No new branches were created and `main` remains untouched.

### Next work

1. Measure the new warm directory-list cache against the uncached native projection and paired OpenSSH baseline; retain it only if end-to-end LIST latency improves materially.
2. Add hit/miss and invalidation observability if the cache demonstrates a measurable benefit; then consider narrower per-directory invalidation without weakening stale-fill protection.
3. For metadata and mutation latency, instrument per-operation CBL calls, transaction duration, Full Sync commit duration and JSON/Fleece conversion separately.
4. Preserve Full Sync and SSH packet ownership; continue comparing only Couchbase Lite against OpenSSH/filesystem.


## Directory listing cache experiment

The storage adapter now includes a bounded, process-local cache for completed directory listings. It stores derived `storage.Entry` snapshots only; Couchbase Lite remains authoritative and all writes retain their existing durable publication path with Full Sync enabled. The cache is capped at 512 directories and 16,384 total entries, skips directories above 4,096 entries, uses a one-second TTL as a backstop, and uses LRU eviction.

Mutation coherence is explicit. Namespace changes and node updates invalidate the cache; writer publication invalidates before and after the durable transaction. A global epoch prevents a directory query that began before invalidation from repopulating stale data afterwards. This first implementation deliberately uses global invalidation rather than a per-account generation map, trading some hit rate for bounded state and a simpler correctness argument. Account identifiers remain part of cache keys, so cached entries cannot be returned across accounts.

The new tests cover snapshot isolation, stale-fill rejection, content metadata updates, rename and remove. A warm-list benchmark has been added alongside the uncached native directory-query benchmark. Performance conclusions remain pending CI measurements; the cache should be retained only if it produces a material end-to-end benefit under realistic read-heavy workloads.


## Directory-cache benchmark review and next bottleneck (2026-12-17)

The bounded directory cache has passed its first paired end-to-end evaluation in [workflow #50062116606](https://github.com/zharia/v-sftp/actions/runs/50062116606), benchmark commit `14ca190fd02b91a8e04ad93bf5dc644b6c896e8b`. The benchmark artifact is [17120643128](https://github.com/zharia/v-sftp/actions/runs/50062116606/artifacts/17120643128).

For the repeated 256-entry SFTP LIST workload, warm-cache v-sftp latency is 0.965 ms at CPU=1 and 1.031 ms at CPU=2, against 1.574 ms and 1.642 ms for OpenSSH/filesystem. This is approximately 1.6× faster (37–39% lower latency) in this benchmark. The isolated storage microbenchmark measured the warm cache at 18–22 μs and the uncached native projection at 2.57–2.73 ms, with the cached path also reducing allocation bytes from approximately 155 KB to 51 KB and allocations from 788 to 26. The isolated result is not the end-to-end claim; the paired SFTP LIST result is the evidence for retaining the cache.

The workload is read-heavy and repeatedly lists the same directory. It does not quantify cache hit rate under mixed mutation traffic. Current global invalidation is conservative and correct but means any mutation can evict every account's cached listings. Do not replace it with a more complex per-directory generation scheme until mixed-workload evidence demonstrates that global invalidation materially suppresses useful hits. Preserve the global epoch stale-fill guard in any future invalidation design.

The cache does not address the principal remaining performance deficits. In the same paired run, metadata lifecycle is 6.2–6.7× slower than OpenSSH, random-offset overwrite 15.8–16.9× slower, append 9.2–11.7× slower, and concurrent upload throughput is materially lower. Disabling Full Sync diagnostically improves these operations, but does not close the gap; Full Sync remains enabled in supported configuration.

The concurrent server CPU profile attributes 57.1% of its short sample to `runtime.cgocall` and 12.5% to `Syscall6`. Upload profiling also shows native-call, syscall, AES-GCM and futex costs. Allocation profiles are dominated by SSH transport packet reads, then SFTP allocator pages and Couchbase chunk/blob buffers. The SSH decrypted-packet copy is required by asynchronous request-worker lifetime and cipher-buffer reuse; do not trade correctness for allocation reductions there.

Next investigation: add low-overhead per-operation instrumentation around native CBL calls and transaction phases, then inspect the metadata lifecycle and random-offset write paths for redundant document fetches, JSON conversions and transaction boundaries. Instrumentation must not alter commit ordering or Full Sync acknowledgement semantics. No further cache complexity or speculative path cache is warranted yet.

All six CI workflows for the benchmark commit passed: core, storage/protocol integration, OpenSSH end-to-end acceptance, live Kubernetes deployment with cold backup/restore, package validation and the paired benchmark. The cache remains on `workstream/storage-adapter`; no branch was created, `main` was not changed, and Full Sync remains enabled.
