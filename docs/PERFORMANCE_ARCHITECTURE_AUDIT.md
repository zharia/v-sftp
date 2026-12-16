# Storage architecture performance audit

**Audited branch:** `workstream/storage-adapter`  
**Audited implementation:** `003f23ce36bf46d0c975153dca3d08d51bd75642` (benchmark trigger commit; storage implementation at `c321d71937b2ede8e9e5c0421234278e814f5d4d`)  
**Status:** Audit findings verified against source; redesign is in progress.

## Executive finding

The measured gap is caused by the interaction of the current adapter architecture and Couchbase Lite's durability mode. The evidence does **not** establish that Couchbase Lite is intrinsically too slow for this workload.

The current implementation amplifies each logical file write into many blob operations, repeated JSON document rewrites, CGo crossings, and synchronous database commits. The database is explicitly opened with `config.fullSync = true`. Couchbase documents that full synchronous durability is dramatically slower than its default mode. It is an intentional durability choice in this project, not an accidental default.

The benchmark batch found approximately:

| Workload | v-sftp | OpenSSH baseline |
|---|---:|---:|
| 1 MiB upload | 129–143 MB/s | 262–329 MB/s |
| 1 MiB download | 349–356 MB/s | 626–663 MB/s |
| 16 MiB upload | 161–184 MB/s | 269–317 MB/s |
| 16 MiB download | 480–704 MB/s | 909–1,152 MB/s |
| Metadata operation | 1.43–1.80 ms | 0.30–0.32 ms |
| Concurrent upload | 33–35 MB/s | 184–283 MB/s |
| Random-offset write | about 0.01 MB/s | about 0.11 MB/s |

These are loopback CI-runner comparisons, not production capacity figures. They are nevertheless sufficiently far apart to identify architectural work, not micro-tuning, as the next step.

## Verified bottlenecks

### 1. One blob per 32 KiB dirty chunk

`internal/storage/couchbase/filesystem.go` uses a 32 KiB chunk size. `Writer.syncLocked` calls `CreateBlob` once for every dirty chunk. A 16 MiB sequential upload therefore creates up to 512 individual blobs, in addition to staging and publication documents.

This is the most obvious avoidable write amplification. Couchbase Lite's C API supports streaming blob writers; the adapter currently uses the in-memory `CBLBlob_CreateWithData` path for every chunk instead.

### 2. Full synchronous durability is forced on every database open

`internal/couchbase/native.c` sets `config.fullSync = true`. The CBL documentation describes this mode as dramatically slower and says it is not enabled by default. The repository's storage contract explicitly promises stable-media durability, so silently disabling it would be a correctness and durability regression.

The redesign must preserve the current guarantee unless a separately specified and accepted durability policy says otherwise. It should reduce the number of durable commits and blob writes, not disguise the cost by weakening the guarantee.

### 3. Repeated document serialization and CGo copying

The Go adapter marshals whole node/stage structures to JSON, the C bridge calls `CBLDocument_SetJSON`, reads call `CBLDocument_CreateJSON`, and Go copies the returned C allocation with `C.GoBytes` before unmarshalling it again. Chunk references are also copied when a replacement writer starts.

This is particularly expensive for directories and files with large chunk maps. The native boundary should expose the required metadata and blob references without round-tripping complete JSON documents for every operation.

### 4. Database access is globally serialized, but reader blob calls bypass that lock

`Engine.transact` and `Engine.read` serialize access to the shared CBL database handle. This is not a lock that can safely be removed: LiteCore database objects and derived objects have concurrency restrictions, and transactions on one database instance are shared.

However, `Reader.ReadAt`, writer read paths, and native reader close currently call methods on retained CBL document objects outside the engine lock. This is an unsafe inconsistency. The correct remedy is a deliberate connection/reader ownership model, not simply deleting the mutex. First restore a coherent concurrency boundary, then benchmark a bounded set of independent database connections if supported by the exact CBL version and deployment model.

### 5. Redundant stage-document writes

`Writer.Close` unconditionally calls `syncLocked`, even when the writer has already successfully synced the exact current snapshot. That rewrites the stage document and renews the lease immediately before publication. A stage-validity guard reuses an unchanged successful Sync. Ordinary Close now coalesces dirty chunks and publishes the file directly in one transaction, avoiding a staging-document write and a second fullSync commit. Explicit Sync still persists a stage document for its durability/recovery semantics.

### 6. Reader and writer error handling can conceal damaged data

The filesystem reader ignores the byte count returned by the native blob read and advances by the requested amount. The writer's `readChunk` also used to fall back to an older base reader after a staged-reader error, potentially hiding a broken staged reference by returning stale data. The fallback has been made strict: a present staged reference must be readable from the staged snapshot, and a referenced chunk with no backing reader is an error. Reader operations now also reject short reads from a present blob instead of silently advancing as though the full request had been satisfied.

## Target architecture

### A. Preserve sparse-file semantics while coalescing sequential writes

**First optimisation implemented:** dirty adjacent 32 KiB chunks are now sorted and coalesced into bounded blobs of up to 4 MiB. The existing sparse chunk index is retained; each logical chunk stores a reference to the shared blob plus its byte offset. Native reads support both this representation and the legacy direct-blob references, so existing data remains readable. A 16 MiB contiguous write should therefore require at most four blob creations rather than 512. This is an architectural reduction in operation count; the new benchmark run must establish its actual throughput, allocation, and disk-write effect.


Do not merely increase the fixed chunk size. That would reduce blob count for sequential uploads but multiply read-modify-write amplification for tiny random writes and sparse files.

Replace the per-chunk blob map with a versioned extent representation:

- Keep a small logical page size for dirty tracking and sparse-hole semantics.
- At Sync/Close, coalesce adjacent dirty pages into larger streamed blob extents (bounded, initially benchmark 1–4 MiB).
- Keep isolated random writes as small extents rather than rewriting an entire large file.
- Store extent start, logical length, and blob reference in the file document.
- Read by locating the covering extent and seeking within its blob stream; absent extents return zeroes.
- Continue reading the existing `chunks` representation during a compatibility window; write only the new extent format after tests and migration validation.

This reduces blob count for sequential workloads without turning sparse files or small random updates into full-file rewrites.

### B. Use the Couchbase Lite streaming blob API

Implement C bridge operations around `CBLBlobWriter_Create`, `CBLBlobWriter_Write`, and `CBLBlob_CreateWithStream`. Feed coalesced dirty runs in bounded buffers; do not materialize a complete large file in Go memory. Keep CBL handles inside the native adapter boundary.

### C. Make the CBL concurrency model explicit

- All operations on one CBL database handle and its derived document/blob objects must obey the documented thread-safety constraints.
- Reader handles must have an explicit lifetime and serialized access policy.
- Measure contention separately from storage latency.
- Only introduce multiple database instances/connections after validating the supported CBL API semantics, process-lock constraints, transaction isolation, and reader snapshot guarantees.
- Do not trade correctness for an apparent parallel benchmark improvement.

### D. Reduce metadata work

- Replace full JSON decode/encode round trips for hot metadata paths with targeted native Fleece property access where practical.
- Avoid loading a directory's full child map and then fetching every child document serially for common listing/stat patterns; benchmark a query/index-backed directory model against the current map.
- Separate lease refresh from payload staging so heartbeats do not become part of the file data commit path.
- Keep namespace publication atomic and preserve stable reader snapshots.

### E. Keep durability explicit

Full Sync currently provides the strongest local crash/power-loss commit guarantee configured by this adapter. It must remain enabled in the production profile until the alternative durability boundary is explicitly specified, tested with crash injection, documented, and accepted. Performance reports must state the durability mode.

## Work sequence and acceptance gates

1. **Correctness/concurrency:** make all CBL handle access obey one explicit ownership model; test short reads, sparse holes, staged-read failures, concurrent readers/writers, unlink/replacement snapshots, and shutdown with open handles.
2. **Streaming extent storage:** implement versioned extents and bounded CBL blob streaming while retaining legacy chunk-map reads.
3. **Metadata hot path:** remove unnecessary JSON/CGo copies and reduce document reads/writes without weakening namespace atomicity.
4. **Concurrency:** benchmark serialized access against validated independent CBL connections; retain only a design that passes race and lifecycle tests.
5. **Benchmark:** rerun the complete SFTP/OpenSSH batch and storage microbenchmarks, including 4 KiB, 64 KiB, 1 MiB, 16 MiB, sparse files, random-offset updates, append, metadata operations, and parallel uploads.

A change is accepted only when correctness/CI passes and the benchmark artifact demonstrates the before/after effect on throughput, latency, allocations, and database/filesystem write volume. Workflow success alone is not a performance result.
