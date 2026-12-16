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

**Original defect:** BeginWrite performed a durable writer-lease or name-reservation transaction, with periodic heartbeat transactions, before the final publication transaction. This added durable metadata work to every file open and created contention for small and concurrent writes.

**Implemented in the current revision:** the engine uses an in-process writer registry for ownership of existing nodes and pending names. The engine already acquires an exclusive process lock for the database, so a second process cannot legitimately own the same database concurrently. Ordinary BeginWrite now reads the current revision and acquires the in-memory ownership key without a database write. Publication validates the base revision.

Explicit Sync continues to persist the writer lease and stage document for crash recovery. Recovery does not reclaim a stage whose ownership key is active in the current process. After a process restart, the in-memory registry is empty and expired persisted stages can be reclaimed. Pending new-file writers remain attached to their path across rename operations.

Core tests, race-check, integration tests, SFTP interrupted-transfer tests, end-to-end acceptance and FUSE acceptance passed for this revision. The comparative benchmark is being rerun to measure the effect of removing the BeginWrite and heartbeat transactions.

### 5. Durability

Couchbase Lite C Full Sync remains enabled. The native configuration currently requests full synchronous durability. Couchbase documentation warns that Full Sync can materially reduce performance; however, weakening it without a defined crash-consistency contract would be reckless. The current changes preserve the durability policy. Any change must distinguish intermediate staging from final publication and be validated with crash/power-loss recovery tests.

### 6. Remaining architectural bottlenecks

- **Global engine mutex:** storage reads and transactions still serialize through one engine lock. This is the leading suspect for the concurrent-upload deficit. The next candidate is a bounded set of independent Couchbase Lite database handles, with per-writer transaction ownership; this requires a dedicated concurrency and recovery test pass.
- **Go/C/JSON copies:** GetJSON and PutJSON still copy and marshal whole documents across the cgo boundary. Typed Fleece access for node metadata and blob extents should reduce metadata allocations and avoid decoding content references for Stat/Lookup operations.
- **Blob staging allocations:** dirty chunks still require assembly into bounded contiguous buffers before blob creation. A native streaming blob-writer path should reduce peak allocations and copies.
- **Durability cost:** Full Sync and transaction commit cost remain. Do not disable Full Sync by default merely to improve a benchmark.
- **Write amplification:** the aggregate process output remains much higher than OpenSSH. Add fixed-iteration database-file and WAL byte accounting, transaction counts, blob counts and fsync measurements before attributing the remaining amplification to Couchbase Lite itself.

## Separate persistence migration

The account/authentication store still uses the legacy `database/sql` subsystem, while filesystem metadata and payload blobs use Couchbase Lite. This split is not the primary cause of the bulk SFTP throughput deficit, but it remains outstanding against the earlier instruction to migrate the remaining SQLite/metadata persistence to Couchbase Lite and remove the old system. It should be completed with an import path and data-preservation tests, not by deleting the SQL store before account and credential migration is verified.

## Next optimisation sequence

1. Benchmark the process-local writer ownership change against the same OpenSSH baseline.
2. If concurrent throughput remains poor, introduce independent CBL handles for writer operations and remove global-lock serialization from blob creation while preserving transaction safety.
3. Add fixed-iteration write-amplification instrumentation and transaction/blob counters.
4. Replace hot-path whole-document JSON round-trips with typed Fleece reads/writes.
5. Add a native streaming blob writer and benchmark allocation/copy reductions.
6. Revisit Full Sync only after the durability model and crash tests are explicit.
7. Complete the separate account/authentication migration to Couchbase Lite.
