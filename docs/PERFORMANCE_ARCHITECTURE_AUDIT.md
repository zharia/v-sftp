# v-sftp storage performance architecture audit

**Repository:** `zharia/v-sftp`  
**Branch:** `workstream/storage-adapter`  
**Audit scope:** SFTP data path, Couchbase Lite persistence, concurrency, recovery and benchmark behaviour.  
**Current implementation:** process-local writer ownership is implemented; its comparative benchmark is being triggered.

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
5. Complete the separate account/authentication migration to Couchbase Lite.
