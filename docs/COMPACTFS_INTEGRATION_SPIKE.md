# compactfs Integration Spike

**Status:** evaluation in progress; no storage migration.
**V-SFTP branch:** `workstream/storage-adapter`
**V-SFTP base:** `0ccb9f6ef992960d6177ed0c860bb00aab585dc5`
**Candidate:** `github.com/lfhy/compactfs`
**Candidate release pin:** `v1.0.3` (`51f9b7ef53760b3cb5331f4181d4174a4cdd8df9`)
**Candidate upstream HEAD inspected:** `016e04cf37d42ea5113a2fca818b756d488f3307` (not a tagged release)

This spike evaluates compactfs as an embedded Go storage engine for V-SFTP. It does not replace or modify the Couchbase implementation, and it does not introduce FUSE, Afero or NBD.

## 1. Initial source inspection

compactfs exposes the intended integration surface in `fs/core`:

- `core.New` constructs the engine.
- `core.FileSystem` implements the protocol-independent `core.Access` interface.
- `core.ResolvePath` resolves paths against the namespace.
- `core.FileSystem.OpenData` / `CreateData` return `core.DataFile`.
- `core.DataFile` exposes random-access I/O, metadata, truncate, sync, flush, fsync and close operations.
- Namespace operations include lookup, create, unlink, rename and paged directory reads.

The SFTP adapter must call these APIs directly. Do not route through `export/fuse`, `export/afero`, NBD or a mounted filesystem.

The current upstream core is a chunk-backed namespace, not a conventional directory of mutable payload files. The local backend stores immutable, content-addressed chunk objects. Its object write path writes a same-directory temporary object, syncs it, renames it into place and syncs the containing directory.

## 2. Proposed conservative engine configuration

| Setting | Spike value |
| --- | --- |
| Backend | `backend.NewLocal(<data-root>)` |
| Metadata | bbolt at an account-scoped path |
| Compression | `codec.Raw{}` |
| Chunk size | 4 MiB |
| Chunking | Fixed chunks; no FastCDC |
| History/versioning | Disabled (`Config.History == nil`) |
| Remote / distributed | Disabled |
| Decoded read cache | Explicitly disabled initially |
| Raw writeback | `cache/writer.Store`, separate local directory |
| Sync policy | Explicitly select and document the strongest bbolt sync policy available in the pinned release |

Raw writeback is distinct from file-level publication. The raw cache persists chunk bytes before metadata can reference them; recovery pins referenced raw chunks before the engine serves requests. The adapter must use the documented recovery path and must never acknowledge an SFTP durability request merely because bytes entered an in-memory buffer.

The engine's local durability boundary must be measured and documented separately for:
- SFTP WRITE response;
- SFTP `SSH_FXP_FSETSTAT` / truncate;
- SFTP `SSH_FXP_FSYNC`;
- handle close;
- backend object publication;
- metadata bbolt commit and native file sync.

## 3. Verified interface mismatch — blocking adapter design

V-SFTP's current `internal/storage` contract is not neutral with respect to write semantics:

- `Writer.Sync` must persist accepted bytes in recoverable staging without publishing the new file.
- `Writer.Close` is defined as the atomic publication boundary.
- A failed close must not expose a partial replacement.
- `Reader` promises a stable view in which metadata and bytes describe the same committed revision.
- `WriteOptions.Exclusive` is defined as an atomic namespace reservation.

compactfs has a different model:

- `core.DataFile.WriteAt` mutates the shared inode's file state.
- Multiple users of an inode are expected to share the same core file/handle state.
- `DataFile.Sync(ctx, false)` can stop at recoverable local raw writeback when configured.
- `CloseLocal` closes after the local recovery boundary.
- It does not promise whole-file invisibility until close or rollback of a partially modified inode after a failed close.

Consequently, a naive method-by-method adapter would falsely claim semantics compactfs does not provide. A correct adapter for the existing contract may require a private temporary inode plus atomic namespace rename, and additional coordination for reader snapshots and exclusive create. That would reintroduce file-level staging in the adapter. It must not be smuggled in as an incidental implementation detail.

**Decision required before implementation:** keep the existing publication-oriented contract and explicitly implement/test its semantics over compactfs, or revise the storage contract to represent ordinary SFTP/POSIX open-file semantics (shared inode, random writes, fsync, close) and adapt Couchbase accordingly. The spike must not silently weaken the contract or disguise a temporary-file protocol as direct storage.

This is a V-SFTP abstraction issue, not a defect attributed to compactfs.

## 4. Account isolation

V-SFTP currently exposes an account-scoped filesystem. The first spike should use one compactfs core instance and one independent metadata database, local object root and raw-writeback root per account. This keeps the compactfs namespace root private to that account and avoids inventing an unverified multi-tenant mapping.

Do not share a raw-writeback cache between metadata databases. compactfs binds a writeback store to a stable metadata owner identity and takes an exclusive process lock.

## 5. Correctness and durability qualification

The adapter test matrix must cover:

- Concurrent sessions opening, reading and writing the same inode.
- Concurrent create/overwrite with exclusive-create races.
- Append and random-offset writes.
- Truncate smaller/larger, including partial-chunk boundaries.
- Sparse files and zero-filled holes.
- Rename replacement, rename across directories, unlink.
- Open-file lifetime after rename/unlink.
- Reader consistency during concurrent mutation.
- Directory enumeration while entries are created, removed and renamed.
- SFTP flush, close and fsync response semantics.
- Raw-cache recovery after process termination.
- Metadata recovery after process termination.
- Fault injection around raw chunk write, raw file sync, raw directory sync, metadata transaction, metadata sync, object upload, object rename and object-directory sync.

Process-kill tests do not establish power-loss durability. OS-crash and power-loss claims require a controlled VM/block-device fault harness and verification of the exact acknowledged data set after recovery.

## 6. Benchmark plan

Run on the same host, filesystem, kernel, Go toolchain, dataset and SFTP client configuration:

1. Existing Couchbase Lite backend.
2. Native filesystem baseline.
3. compactfs adapter.

Separate engine microbenchmarks from end-to-end SFTP results. Record p50/p95/p99 latency, throughput, CPU, allocations, RSS, queue depth, sync latency, bytes written to backend and raw cache, and write amplification.

Workloads:
- sequential upload/download at 1 MiB, 4 MiB and larger sizes;
- random-offset overwrite and append;
- small-file create/stat/rename/unlink;
- directory enumeration;
- 1/8/16/32 concurrent clients;
- 100,000 / 1,000,000 / 10,000,000 files for metadata residency.

The namespace is loaded into an in-memory metadata snapshot/index at open. Memory must therefore be measured empirically at each scale, including startup time and GC behaviour; do not extrapolate from a small directory benchmark.

All three alternatives must use equivalent durability boundaries. A local-cache acknowledgement must not be compared with a backend-fsynced acknowledgement as though they were equivalent.

## 7. Acceptance gates

No adoption recommendation until all of the following have evidence:

- The adapter honours the chosen storage contract.
- SFTP semantics pass the full correctness matrix.
- Process/OS/power-loss recovery claims are separately qualified.
- No data corruption, missing acknowledged writes or inconsistent namespace state.
- Paired benchmarks show a meaningful advantage over Couchbase Lite without unacceptable regression against native filesystem storage.
- Memory, startup and concurrency remain acceptable at 100k, 1m and 10m files.
- The dependency footprint and release provenance are acceptable.

## 8. Current outcome

compactfs is a credible candidate for the storage-engine spike. The direct core API and explicit local raw-writeback recovery are relevant to V-SFTP. However, the existing V-SFTP writer/reader contracts encode stronger whole-file publication and snapshot guarantees than compactfs's direct file API supplies. This semantic mismatch is the first gate; performance benchmarking an adapter that silently violates it would produce invalid evidence.

No dependency has been added and no production storage path has changed in this phase.
