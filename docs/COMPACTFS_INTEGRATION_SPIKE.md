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

**Spike implementation decision:** retain the current contract unchanged for this evaluation and test the smallest compatibility layer: one private, uniquely named temporary inode per writer; direct random-offset writes through a shared compactfs `DataFile`; local durable sync at `Writer.Sync`; then a single namespace rename at successful `Writer.Close`. Use compactfs' atomic `RenameEntryFlags(..., meta.RenameNoReplace)` for exclusive publication. No persistent reservation records, leases, provenance records or commit coordinator are to be added.

This is deliberately an adapter-level temporary-file protocol, not a claim that compactfs itself provides whole-file publication. It is acceptable only if the tests prove that the temporary inode remains invisible at the destination until close, that rename preserves existing open-handle behaviour, and that failed close/abort leaves the old destination intact. A startup reaper may remove abandoned adapter temp entries; it must be bounded, account-scoped and safe against active writers. If these guarantees cannot be met with the native core API, stop and report the exact incompatibility rather than weakening the contract.

This is a V-SFTP abstraction/adapter question, not a defect attributed to compactfs.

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

At the time this initial evaluation section was written, no dependency had been added. The later source milestone below pins v1.0.3 for an isolated engine experiment; no production storage path has changed.


## 9. Pinned-release API audit (v1.0.3)

The earlier API inventory is now checked against the actual tagged source:

- `core.New(Config, ...option.Option)` requires both a `chunk.Store` and either `meta.Options` or an injected `meta.Namespace`.
- `core.Access` is the intended protocol-neutral namespace interface. It exposes inode-based lookup/create/unlink/rename, directory paging, `OpenData`/`CreateData`, metadata updates and sync operations.
- `core.DataFile` is the correct shared open-inode abstraction. It exposes `ReadAt`, `WriteAt`, `Truncate`, `Sync(ctx, backend)`, `Close` and `CloseLocal`. The `FileSystem.OpenFile` / `CreateFile` helpers are concrete convenience methods, not methods on `Access`.
- `meta.RenameNoReplace` is an explicit native atomic no-replace flag. This is the primitive required for exclusive publication; a preflight Stat followed by ordinary rename is not equivalent.
- `meta.Options{Path, Engine, SyncPolicy, SyncInterval}` selects bbolt explicitly. `meta.SyncPolicy` must be set deliberately; bbolt's `SyncAlways` path performs database sync at the requested boundary, whereas interval mode coalesces fsyncs. The implementation must use the exact pinned constant after confirming its declaration and test the actual boundary.
- `backend.NewLocal(root)` constructs the local immutable-object backend.
- `core.FileSystem.Close` persists local writes and stops workers. With raw writeback configured, the embedding application must call filesystem `Sync` first when it requires backend uploads to drain.

The pinned module's `go.mod` has a broad direct dependency set, including AWS SDK/S3, Pebble, WebSocket and FPGA/compression packages even though this spike selects local storage and bbolt. Go's lazy package loading means not every dependency is necessarily compiled into the binary, but module download, vulnerability and supply-chain exposure still need measuring. Dependency footprint is now an explicit gate, not an assumed advantage over Couchbase.

The exact raw-writeback configuration is not yet locked. In particular, `Config.Staging` accepts an already opened `writer.Store`; the embedding application must open it with an account/metadata-owner identity, call `Recover` using the namespace's dirty raw references before serving requests, and close it only after the core has stopped. Do not claim recovery is wired until this lifecycle is implemented and exercised.

## 10. Work completed in this pass

- Corrected the integration design to use the tagged `core.Access` / `core.DataFile` API rather than treating concrete convenience methods as the abstract interface.
- Confirmed native no-replace rename exists and can underpin `WriteOptions.Exclusive` without a reservation database.
- Confirmed explicit bbolt selection and a strong sync policy are available.
- Identified broad module dependency metadata as a qualification item.
- Selected the minimal temporary-inode compatibility experiment; the V-SFTP storage contract remains unchanged.

**Initial evaluation status (superseded by the source milestone below):** adapter, dependency pin, recovery lifecycle and benchmark harness had not yet been committed. Couchbase remains intact.

## 11. Engine assembly and remaining implementation work

The tagged README confirms that the embedding application assembles the chunk store directly; there is no separate `chunk.NewStore` constructor. The minimal local-engine assembly is therefore:

1. Create the account's local immutable-object backend with `backend.NewLocal(accountRoot)`.
2. Construct `&chunk.Store{Backend: objects, Codec: rawCodec}` using the pinned release's raw codec implementation.
3. Open account-scoped metadata with `meta.Options{Path: ..., Engine: meta.EngineBolt, SyncPolicy: ...}`.
4. Open the raw writer cache with `writer.Open(root, capacity, metadataOwner)`; its owner string must be stable and unique to the account metadata database.
5. Pass the chunk store, metadata options, fixed 4 MiB chunk size, explicit read-cache policy and writer store to `core.New`.
6. Verify the actual recovery path in `core.New`/startup before accepting sessions. On shutdown, stop SFTP handles, synchronize/drain the core as required, close the core, then release any externally owned cache/backend resources in the documented order.

The exact raw codec symbol and metadata sync-policy constant must be imported from the tagged package source, not guessed from documentation. The implementation must not use a moving upstream revision.

The standalone account-scoped engine lifecycle is now implemented. The next source milestone is the narrow temporary-inode Writer/Reader adapter, accompanied by focused tests for visibility, no-replace races, rename/unlink handle lifetime, abort, restart recovery and sync boundaries. End-to-end SFTP wiring remains gated on those tests.

This ordering deliberately avoids contaminating the existing Couchbase runtime while the semantic adapter is still unproven.


## 12. First source milestone: isolated engine lifecycle

The first implementation slice is now present in `internal/storage/compactfs`:

- `Open(Config)` hashes the account identity before deriving its on-disk root. Metadata, immutable objects and raw writeback live in separate account-scoped locations.
- The local backend is `backend.NewLocal`; the chunk store uses `codec.Raw{}`, fixed 4 MiB windows and fixed chunking.
- Metadata explicitly selects bbolt with `meta.SyncAlways`; history, decoded cache and remote/distributed features remain disabled.
- Raw writeback is opened with a stable account-owner identity and a positive caller-supplied capacity. The core's own startup path validates dirty references and calls raw-cache recovery before `Open` returns.
- `Access()` exposes only the protocol-neutral `core.Access` interface. No FUSE/Afero/NBD path is involved.
- `SyncBackend` is an explicit stronger operation. Normal local durability is per-open-file `DataFile.Sync(ctx, false)`; `core.Access.Sync(ctx)` drains staged data to the local immutable-object backend.
- Shutdown closes the core before releasing the raw-cache process lock. Core shutdown flushes mutable state to recoverable local writeback; it does not silently claim that all objects have been drained to the backend.

Integration tests exercise account-root isolation, local-sync / close / reopen recovery, atomic replacement preserving an existing open reader, and no-replace rename preserving both source and destination on conflict. These are process-level tests, not OS-crash or power-loss tests.

**Still not implemented:** the storage.Filesystem adapter, temporary-inode Writer/Reader, abandoned-temp cleanup, atomic replacement/handle-lifetime tests, SFTP wiring and comparative benchmarks. The Couchbase implementation remains the only production backend. The CompactFS package is not yet selectable by account configuration.

## 13. Dependency qualification

The v1.0.3 module brings a substantial dependency graph, including AWS SDK v2/S3, Pebble, WebSocket, Reed-Solomon, FPGA codec support and a forked go-fuse replacement in its own module. V-SFTP imports only the local core, bbolt, raw codec and writeback packages in this milestone; however, Go module graph selection still sees the upstream requirements. CI must therefore check for unintended version upgrades, build breakage and vulnerability/licence issues before this pin is accepted.

The source dependency is pinned to the tagged `v1.0.3`; no untagged upstream code is used.


## 14. CI and module-graph result

The first complete Core CI run after the engine milestone passed after applying `go mod tidy` in the runner: short unit tests, Couchbase storage race tests, `go vet`, all-package build and the SFTP benchmark-harness compile all completed successfully. The same run demonstrated that the original hand-merged `go.sum` was not sufficient: the CompactFS module's own archive and go.mod hashes had to be added, and the module graph had to be tidied.

The tidy result expands V-SFTP's `go.mod` from 44 to approximately 111 lines. In particular, Minimal Version Selection raises `github.com/hanwen/go-fuse/v2` from v2.8.0 to v2.12.1 and `golang.org/x/sys` to v0.46.0. It also introduces a sizeable indirect graph, including AWS SDK v2/S3, Pebble, FPGA codec, WebSocket, Reed-Solomon and related dependencies. The source imports only the local core-facing packages, but their package-level imports still bring much of this graph into the build.

The repository now commits the tidy module graph and verified v1.0.3 checksums. Core CI has been changed to run `go mod tidy -diff`, so future module drift is detected rather than silently repaired in the runner. This dependency expansion is an explicit cost of the candidate and must be included in the final adoption decision.

**Current implementation boundary:** `internal/storage/compactfs.Engine` is an isolated engine bootstrap and lifecycle, not yet an implementation of `storage.Filesystem`. It is not wired into account selection, authentication or SFTP sessions. Couchbase remains the sole active backend.


## 15. Adapter milestone and current CI qualification

The earlier sections describe the state at their respective milestones. They are superseded by this section where status differs.

The isolated adapter is now implemented in `internal/storage/compactfs/filesystem.go` and satisfies the existing `storage.Filesystem` interface without changing the Couchbase implementation:

- Each write is directed to a uniquely named private inode under the hidden account-local `.v-sftp-tmp` directory.
- Data I/O is performed through CompactFS `core.DataFile` random-offset methods.
- `Writer.Sync` calls `DataFile.Sync(ctx, false)`, which is the configured recoverable local raw-writeback boundary.
- Successful `Writer.Close` flushes and publishes the temporary inode through a namespace rename. Exclusive publication uses CompactFS `meta.RenameNoReplace`; a Stat-then-rename check is not used as the atomicity primitive.
- Abort and startup recovery remove unpublished temporary inodes. The recovery pass is account-scoped and runs before writes are accepted.
- A transient process-local writer registry prevents conflicting writers and namespace operations from invalidating active writer targets. It is not a persistent reservation or lease subsystem.
- Existing readers retain their opened inode while a replacement is published. The adapter preserves the V-SFTP reader contract by binding metadata at open and reading through the opened data handle.

The adapter tests cover unpublished visibility, overwrite publication, exclusive-create conflict, abort, random-offset writes, append, sparse extension, truncation, unlink/rename with open handles, temporary-file recovery, and active-writer coordination. The engine test suite now also launches a child process, performs local durable sync, and terminates it with `os.Exit` without closing the file, core or raw-writeback store. The parent reopens the volume and verifies the acknowledged bytes. This is an abrupt process-termination test; it does not prove OS-crash or power-loss durability.

### CI result

The latest fully completed CI set at commit `41bc552a4512ad67cf95839f3225610b97c03f23` passed all eight workflows: Core CI, integration tests, end-to-end/OpenSSH acceptance, kernel FUSE acceptance, container deployment, package validation, Kubernetes validation, and live Kubernetes deployment/backup/restore. Core CI included CompactFS adapter race checking, vet, full package compilation and benchmark-harness compilation.

### Benchmark harness added

`internal/storage/compactfs/benchmark_test.go` adds storage-adapter benchmarks for:

- Write and read at 4 KiB, 64 KiB, 1 MiB and 16 MiB.
- Namespace write/stat/rename/remove.
- Parallel independent 64 KiB uploads.

The benchmark workflow now runs these beside the Couchbase Lite storage-layer microbenchmarks and retains the output as `storage-benchmark-compactfs.txt`. These are adapter-level comparisons under the configured local raw-writeback acknowledgement boundary. They must not be represented as backend-object-drained or power-loss-durable comparisons.

**The benchmark source and workflow changes are committed, but no benchmark results are yet available for this new CompactFS suite.** The paired benchmark run must complete before drawing performance conclusions.

### Remaining qualification gates

1. Execute the new benchmark suite and inspect raw samples, allocations and resource usage.
2. Add scale tests for 100k / 1m / 10m namespace entries, measuring startup, RSS and GC.
3. Add deterministic fault injection around raw chunk write/sync, metadata commit/sync and backend object publication.
4. Run process termination recovery tests at each boundary; separately qualify OS-crash and power-loss behaviour using a controlled VM/block-device harness.
5. Audit the actual built binary, module graph, licences and vulnerabilities for the expanded CompactFS dependency tree.
6. Only after those results, decide whether to wire CompactFS into account selection. Couchbase remains the production backend; no migration or main-branch change has occurred.


## 16. First paired benchmark results (17 December 2026)

The SFTP performance benchmark workflow completed successfully at commit `87fd19b557b15dca83b21db24dd7e680ca2fd70c`. Its artifact contains both `storage-benchmark-compactfs.txt` and `storage-benchmark-couchbase.txt`, along with environment details and CPU/allocation profiles.

Runner: Linux x86_64, Go 1.25.0, Azure VM, AMD EPYC 9V74, 4 vCPUs, 15 GiB RAM. These are hosted-runner measurements, not target-hardware results.

### CompactFS adapter observations

Across the three samples per CPU setting:

- 4 KiB writes: approximately 0.266–0.321 ms/op, 24.7–25.4 KiB allocated and 280–282 allocations/op.
- 4 KiB reads: approximately 8.0–8.23 µs/op, 480 B and 5 allocations/op.
- 1 MiB writes: highly variable, approximately 0.356–1.30 ms/op (with one additional 0.974 ms sample), roughly 24.8–26.3 KiB allocated.
- 1 MiB reads: approximately 45.5–55.6 µs/op, 482 B and 5 allocations/op.
- 16 MiB writes: highly variable, approximately 2.48–131 ms/op across samples; the outlier makes the current short-run throughput unsuitable as a stable estimate.
- 16 MiB reads: approximately 0.74–1.22 ms/op, around 3.0 KiB and 20 allocations/op.
- Namespace create/stat/rename/remove: approximately 0.28–0.61 ms/op, 26.7–28.2 KiB and 345–357 allocations/op.
- Parallel independent 64 KiB uploads: approximately 0.46–1.25 ms/op, 62–63 KiB and 336–338 allocations/op.

### Couchbase comparison and interpretation

The Couchbase 4 KiB write samples were approximately 0.62–1.20 ms/op, while 4 KiB reads were approximately 4.0–4.16 µs/op. Its 1 MiB writes were approximately 2.51–5.61 ms/op and reads approximately 40.7–40.9 µs/op. Couchbase namespace write/stat/rename/remove measured approximately 1.63–2.34 ms/op.

On this runner and this microbenchmark, CompactFS appears faster for small-file publication and 1 MiB writes, while Couchbase reads are faster in the sampled 4 KiB and 1 MiB cases. These results are directional only. They are not yet a fair durability-equivalent comparison: CompactFS `Writer.Sync` is configured to acknowledge recoverable local raw writeback, whereas backend object drain is a stronger boundary. The benchmark's `Writer.Close` and cleanup behaviour must also be checked against the exact Couchbase benchmark path before treating write timings as equivalent.

The 16 MiB write variance is material. Do not extrapolate these results to production throughput, concurrency saturation or native-filesystem parity.

### Decision

The benchmark is sufficient to justify continuing the spike; it is not sufficient to select CompactFS. Next benchmark work must:
1. Separate local-recoverable sync, backend-drained sync and close/publication timings as distinct operations for both adapters.
2. Increase benchtime and sample count, pin CPU parallelism, and report median plus dispersion rather than selecting the best sample.
3. Add native filesystem baselines under the same durability boundaries.
4. Measure cold and warm reads separately.
5. Add 100k/1m namespace residency and startup tests before attempting 10m.
6. Retain the raw artifact and exact runner metadata for every comparison.

The workflow run succeeded. The benchmark output is retained in Actions artifact `sftp-benchmarks-87fd19b557b15dca83b21db24dd7e680ca2fd70c`. No migration decision follows from these preliminary measurements.
## 17. Durability-boundary benchmark correction

The first paired benchmark did not time equivalent acknowledgement paths. The Couchbase storage benchmark uses the production Open path (Full Sync enabled) and times Writer.Close, which commits the staged file. The original CompactFS adapter benchmark also timed Writer.Close, but that path closes the data handle at the local recoverable raw-writeback boundary and publishes the temporary inode; it does not drain staged chunks to the immutable-object backend.

A new BenchmarkCompactFSDurabilityBoundaries suite now reports three separate measurements for 1 MiB writes:

- local-recoverable-sync: time spent in Writer.Sync; setup and payload writes are excluded.
- close-publication-after-local-sync: time spent in Writer.Close after a successful local sync; this captures local handle close plus namespace publication.
- backend-drain-after-publication: time spent in Engine.SyncBackend after local sync and publication; this captures draining staged chunks to the local immutable-object backend.

The benchmark workflow now runs the Couchbase and CompactFS storage microbenchmarks with a 1 second benchtime, five samples and one pinned Go benchmark CPU setting. This improves repeatability without extending the much longer end-to-end SFTP workload. The separate measurements are not mathematically additive and should not be summed as though they were a single transaction; they expose where each engine spends time.

The Couchbase Full Sync close measurement remains the closest production acknowledgement comparator for an SFTP writer close. CompactFS local sync alone is not equivalent to it. The CompactFS close-publication and backend-drain measurements make the additional durability stages visible, but a final comparison still needs a declared service-level policy: either acknowledge local recoverable persistence for both products (which Couchbase's production Full Sync path does not currently offer), or compare Couchbase Full Sync close against the combined CompactFS local-sync + publication + backend-drain path. No adoption decision is made from the prior benchmark table.


## 18. Corrected benchmark batch and current interpretation (17 December 2026)

The corrected benchmark workflow completed successfully at commit `e31f4d09fbb1cdfb9834a456fccf642b6f3f955a` (Actions run `50115126092`). All nine related CI workflows passed, including adapter race checks, integration/OpenSSH acceptance, container and Kubernetes validation, package validation, FUSE lifecycle, and the full benchmark batch. The benchmark artifact is `sftp-benchmarks-e31f4d09fbb1cdfb9834a456fccf642b6f3f955a`.

Runner: Go 1.25.0, Linux x86_64, AMD EPYC 9V74, 4 vCPUs, 15 GiB RAM, Azure hosted VM. Results are not target-hardware measurements.

### Storage microbenchmarks

Five one-second samples at `-cpu=1` produced these median observations:

| Operation | Couchbase Lite | CompactFS adapter |
| --- | ---: | ---: |
| 4 KiB write | 0.664 ms | 0.261 ms |
| 4 KiB read | 4.54 µs | 8.71 µs |
| 1 MiB write | 2.85 ms | 0.387 ms |
| 1 MiB read | 45.4 µs | 51.9 µs |
| Namespace write/stat/rename/remove | 1.67 ms | 0.266 ms |

The CompactFS write figures above are **not a durability-equivalent comparison**: the generic adapter benchmark writes and closes but does not explicitly call `Writer.Sync`, while the Couchbase production open path uses Full Sync. The numbers are retained as implementation-path timings only and must not be described as a like-for-like durable write advantage. The next benchmark revision must explicitly include local-recoverable `Writer.Sync` in the CompactFS write path and retain backend drain as a separate measurement.

CompactFS read performance is close to Couchbase for 1 MiB and slower for 4 KiB in this run. Its read allocation footprint is lower in the sampled adapter path (480–481 B, 5 allocations versus 1,024 B, 1 allocation); allocation count alone is not a performance verdict.

### Explicit CompactFS durability boundaries

For the dedicated 1 MiB durability suite, the median of five samples was:

| Boundary | Median |
| --- | ---: |
| Local recoverable sync | 0.513 ms |
| Close/publication after local sync | 0.263 ms |
| Backend drain after publication | 6.60 ms |

The samples showed one local-sync outlier at 1.82 ms; backend drain ranged from 5.62 to 6.94 ms and allocated approximately 1.13–1.31 MB per operation. These are separately timed boundaries; they are not guaranteed to be additive. Nevertheless, backend drain is a materially more expensive stage than local sync/publication on this runner. Couchbase's 1 MiB Full Sync close median was 2.85 ms, so the evidence does not support claiming that CompactFS's complete backend-drained path is faster. The service-level acknowledgement policy must be decided before a final performance comparison.

### Namespace and end-to-end observations

The Couchbase directory-list microbenchmark exposes a significant implementation distinction: fetching a directory document natively took approximately 20–23 µs, whereas fetching each of the 256 child documents individually took approximately 4.27–4.58 ms. The latter is an avoidable N+1 pattern, not a fair native directory-list comparison. A CompactFS directory-list benchmark has now been added for 256 and 5,000 entries; its first result is pending in the current benchmark run. Namespace startup/RSS at 100k/1m/10m entries remains unmeasured.

The workflow also completed end-to-end SFTP workloads against both V-SFTP and OpenSSH's file-backed server, including transfers through 16 MiB, metadata, random-offset writes, append, concurrent uploads and directory listing. These runs establish a repeatable harness, not a clean storage-engine comparison: SSH protocol/server implementation, client buffering, host filesystem and durability settings all contribute. Use the raw artifact for subsequent workload-level analysis; do not infer storage-engine superiority from these figures.

### Actions and next engineering changes

1. The generic CompactFS write benchmark now calls `Writer.Sync` before `Writer.Close`, so its write path includes the adapter's declared local-recoverable acknowledgement boundary.
2. The CompactFS adapter directory enumeration benchmark now covers 256 and 5,000 entries, allowing comparison with the Couchbase 256-entry benchmark and a larger-directory stress point.
3. Add bounded namespace scale qualification beginning at 100k entries, recording creation time, cold reopen/startup time, steady-state RSS and GC. Increase to 1m only if 100k remains within a controlled resource envelope; 10m is not to be attempted by extrapolation.
4. Audit the built binary and dependency graph for size, licences and known vulnerabilities.
5. Add deterministic fault injection around local raw write/sync, metadata commit/sync and backend object publication. Keep process-kill results distinct from OS-crash/power-loss claims.

No adoption decision follows from this batch. Couchbase remains the production backend, `main` remains untouched, and this work remains on `workstream/storage-adapter`.


## 19. Corrected synced-write benchmark and interrupted directory qualification (17 December 2026)

Actions run [50128628934](https://github.com/zharia/v-sftp/actions/runs/50128628934), commit `f70e69a24cee4067e4a57f2251b1306e75bab201`, reached the CompactFS benchmark step but was cancelled when the 45-minute job limit was exhausted. The artifact was preserved. Couchbase's storage microbenchmarks completed; the CompactFS write/read/namespace/concurrent-upload benchmarks completed; the CompactFS directory-list benchmark began but produced no sample and no PASS result. Later sparse-index, OpenSSH and profiling stages were skipped. This is an incomplete benchmark batch, not a test assertion failure.

Runner: Linux x86_64, Go 1.25.0, Intel Xeon Platinum 8573C, 4 vCPUs, 15 GiB RAM, Azure hosted VM. The benchmark artifact reports a 45-minute overall job limit. The 5,000-entry CompactFS directory fixture was being populated in the same long-running benchmark step as the storage microbenchmarks. The previous command also repeated every CompactFS benchmark five times with a one-second benchtime. This coupled unrelated work and made the suite vulnerable to exhausting the job budget before useful directory-list evidence was produced.

### Completed CompactFS measurements

The corrected write benchmark explicitly calls `Writer.Sync` before `Writer.Close`. Median of the five recorded samples in this interrupted run:

| Operation | CompactFS median | Range |
| --- | ---: | ---: |
| 4 KiB write + local recoverable sync + close | 0.632 ms | 0.559–0.724 ms |
| 64 KiB write + local recoverable sync + close | 0.625 ms | 0.564–0.637 ms |
| 1 MiB write + local recoverable sync + close | 0.810 ms | 0.786–0.845 ms |
| 16 MiB write + local recoverable sync + close | 3.52 ms | 3.35–3.95 ms |
| 4 KiB read | 4.02 µs | 3.95–4.14 µs |
| 64 KiB read | 5.86 µs | 5.74–5.96 µs |
| 1 MiB read | 44.84 µs | 43.44–45.21 µs |
| 16 MiB read | 1.18 ms | 1.15–1.19 ms |
| Namespace write/stat/rename/remove | 0.647 ms | 0.629–0.655 ms |
| Concurrent independent 64 KiB upload | 0.747 ms | 0.730–0.791 ms |

For context, the Couchbase benchmark in the same artifact recorded medians of approximately 0.768 ms for 4 KiB Full Sync write, 2.73 ms for 1 MiB Full Sync write, 2.15 µs for 4 KiB read, 39.9 µs for 1 MiB read and 1.79 ms for its namespace operation. These are useful directional observations only. CompactFS's timed acknowledgement is local recoverable raw writeback; Couchbase's production path uses Full Sync. The write timings are therefore not durability-equivalent. CompactFS reads were slower in the 4 KiB and 1 MiB cases; namespace timings favour CompactFS in this particular microbenchmark but require workload-level corroboration.

### Benchmark workflow correction

The workflow was changed to prevent the directory fixture from starving the rest of the evidence:

- The main CompactFS storage batch now runs write/read/namespace/concurrent-upload cases at 300 ms and three samples.
- Directory enumeration is isolated in its own step, runs once with `-benchtime=1x`, and has a 25-minute step budget and 20-minute Go test timeout.
- The overall job budget is increased from 45 to 60 minutes.
- The 256- and 5,000-entry cases remain in scope; neither has been silently removed or treated as successful without output.

The interrupted run does not supply CompactFS directory-list latency. A fresh run is required to validate the workflow correction and obtain those samples. The SFTP/OpenSSH comparisons, sparse-index benchmark and profile stages also remain outstanding for that run.

### Qualification status

No adoption decision follows. The corrected local-sync write samples are materially more stable than the earlier outlier-heavy batch, but they still do not establish parity with Couchbase Full Sync or backend-drained CompactFS durability. Directory-list performance, namespace startup/RSS at 100k entries, deterministic storage fault injection, actual binary dependency/licence/vulnerability audit, and OS-crash/power-loss qualification remain open. Couchbase remains the production backend; `main` is untouched.


## 20. Full benchmark batch completed (17 December 2026)

The repaired benchmark workflow completed successfully on commit `ad9cddf34621652d09c180cabfd05a82accf9e1e` (GitHub Actions run [50140254169](https://github.com/zharia/v-sftp/actions/runs/50140254169)). The runner was Ubuntu 24.04, Go 1.25.0, AMD EPYC 7763, four vCPUs and 15 GiB RAM. All benchmark steps completed, including the previously timing-out CompactFS directory-list step.

### CompactFS adapter microbenchmarks

Three samples per operation; figures below are medians of the reported `ns/op` values. The write benchmark includes local recoverable `Writer.Sync` and close, but does not drain all staged chunks to the immutable-object backend.

| Operation | Median |
| --- | ---: |
| 4 KiB write + local sync + close | 0.511 ms |
| 64 KiB write + local sync + close | 0.524 ms |
| 1 MiB write + local sync + close | 0.630 ms |
| 16 MiB write + local sync + close | 3.186 ms |
| 4 KiB read | 8.092 µs |
| 64 KiB read | 10.732 µs |
| 1 MiB read | 49.365 µs |
| 16 MiB read | 0.743 ms |
| Namespace write/stat/rename/remove | 0.544 ms |
| Concurrent independent 64 KiB upload | 0.778 ms |

### Couchbase Lite microbenchmarks on the same runner

The corresponding Couchbase Lite storage microbenchmarks report five samples. Selected medians:

| Operation | Couchbase Lite median |
| --- | ---: |
| 4 KiB Full Sync write | 0.738 ms |
| 1 MiB Full Sync write | 2.797 ms |
| 4 KiB read | 3.784 µs |
| 1 MiB read | 43.371 µs |
| Namespace operation | 2.013 ms |
| Cached directory listing | 31.651 µs |

These are useful directional measurements, not a durability-equivalent contest. CompactFS's measured write boundary is local recoverable raw writeback; Couchbase Lite's write benchmark uses Full Sync. CompactFS reads are slower in these small and medium cases, while its namespace microbenchmark is faster. The CompactFS directory-list command completed successfully, but its output was not included in the uploaded artifact because the artifact manifest omitted `directory-list-compactfs.txt`. That is now corrected in the workflow; no CompactFS directory-list latency is claimed from this run.

### End-to-end SFTP versus OpenSSH

The same SFTP benchmark harness ran against V-SFTP (Couchbase Lite) and an isolated OpenSSH server backed by the runner's filesystem. Median throughput across the six reported samples (two CPU settings, three repetitions):

| Workload | V-SFTP | OpenSSH file-backed |
| --- | ---: | ---: |
| 4 KiB upload | 3.22 MB/s | 7.94 MB/s |
| 4 KiB download | 5.42 MB/s | 7.08 MB/s |
| 1 MiB upload | 116.38 MB/s | 149.27 MB/s |
| 1 MiB download | 246.45 MB/s | 288.58 MB/s |
| 16 MiB upload | 128.73 MB/s | 157.96 MB/s |
| 16 MiB download | 398.22 MB/s | 453.49 MB/s |

This establishes that the current Couchbase-backed V-SFTP implementation remains slower than the file-backed OpenSSH baseline in these measured end-to-end workloads. It does not establish that CompactFS improves SFTP throughput: the end-to-end harness did not run the CompactFS adapter as a selectable server backend. The CompactFS adapter is still isolated from production wiring.

### Additional evidence and interpretation

- The CompactFS and Couchbase adapter microbenchmarks both passed.
- The CompactFS directory-list step passed, but the raw output was accidentally omitted from the artifact. The workflow now preserves it for the next run.
- The sparse chunk-index benchmark measured the sorted-index lookup at approximately 34.9 ns versus approximately 48.7 µs for the map-scan reference. This is an isolated algorithm comparison, not a whole-request speedup.
- The SFTP end-to-end results show no broad performance advantage over OpenSSH yet. Small uploads and large transfers are consistently slower in this run.
- The benchmark host is a shared hosted VM; results are a baseline, not a production capacity claim.

**Outcome unchanged:** Couchbase Lite remains the production backend. CompactFS qualification remains open. The next useful work is to capture the CompactFS directory-list result, quantify namespace startup/RSS at 100k and 1m entries, and add an end-to-end CompactFS-backed SFTP comparison only after the adapter is wired behind the existing storage contract without changing its semantics. OS-crash/power-loss qualification and dependency/licence/vulnerability review also remain open.


## 21. Directory-list benchmark output audit (17 December 2026)

The corrected artifact manifest worked: run [50142145201](https://github.com/zharia/v-sftp/actions/runs/50142145201) contains `directory-list-compactfs.txt`. Inspection found a second issue in the benchmark invocation rather than the adapter: it used `-benchtime=1x`, and Go emitted only a one-iteration allocation line (`0 B/op, 0 allocs/op`) without a usable elapsed-time result. The fixture setup completed for both 256 and 5,000 entries, and both cases passed, but this is not a latency measurement.

The benchmark source correctly stops the timer while populating entries, then resets it before repeated calls to `Filesystem.List`. The workflow now runs this benchmark with `-benchtime=300ms -count=3`, so it will report meaningful ns/op and allocation measurements while retaining fixture setup outside the timed region. No directory-list performance claim is made from run 50142145201; the next artifact must supply the actual timing data.


## 22. Benchmark workflow separation (17 December 2026)

The former single benchmark workflow combined end-to-end SFTP throughput, OpenSSH baseline setup, Couchbase storage microbenchmarks, CompactFS adapter microbenchmarks, directory-list qualification, sparse-index measurements, Full Sync isolation, CPU/allocation profiling, and concurrent-upload profiling in one sequential 60-minute job. This made unrelated diagnostics serial dependencies and meant a late profiling or fixture problem could delay otherwise complete benchmark evidence.

The monolithic workflow has been replaced by four focused workflows:

- **SFTP throughput** (`.github/workflows/sftp-throughput.yml`): one focused job runs V-SFTP and the OpenSSH file-backed baseline sequentially on the same runner. Keeping both measurements on one host preserves the comparison's hardware and runtime environment. This workflow is triggered by the existing benchmark trigger file or manually. Its benchmark selector is restricted to `BenchmarkSFTPTransfer` (upload/download sizes only); metadata lifecycle, random-offset writes, append, concurrent uploads and directory listing do not inflate the routine throughput result. Those remain separate storage/profiling qualification concerns.
- **Storage backend benchmarks** (`.github/workflows/storage-benchmarks.yml`): independent Couchbase Lite, CompactFS adapter, and CompactFS directory-list jobs. It is manually dispatched, so storage qualification does not run on every ordinary source commit.
- **SFTP durability diagnostics** (`.github/workflows/durability-diagnostics.yml`): Full Sync isolation and no-Full-Sync diagnostic comparisons are opt-in and run independently of the throughput baseline.
- **SFTP profiling diagnostics** (`.github/workflows/profiling.yml`): CPU/allocation profiles and concurrent-upload profiling are opt-in via manual dispatch. Profiling overhead is no longer imposed on routine throughput measurements.

Each job has its own timeout and artifact. Independent storage qualification jobs execute separately; profiling and durability diagnostics are isolated from routine throughput measurements. The profiling workflow remains available when a benchmark regression warrants deeper investigation.

Routine CI triggers have also been narrowed to the files and components each suite validates: core Go changes trigger core CI; storage/SFTP changes trigger integration; OpenSSH protocol changes trigger end-to-end acceptance; FUSE, container, Kubernetes and packaging changes trigger their respective acceptance workflows. Each workflow still runs on manual dispatch. Documentation-only changes and unrelated workflow edits no longer fan out across every acceptance suite.

This separation intentionally does not weaken correctness tests or alter durability semantics. It removes unrelated work from routine benchmark runs and makes the workflow name, result and artifact correspond to one testing concern. The previous long-running benchmark run is historical evidence from the old workflow; the new workflows must complete successfully before their execution time and output are considered validated.

**Qualification status:** workflow refactor committed on `workstream/storage-adapter`; no branch was created, no merge was performed, and `main` remains untouched.

### Durability diagnostic configuration correction

During review of the separated workflows, the opt-in durability diagnostic was found to set `V_SFTP_BENCH_FULL_SYNC=false` for both benchmark steps. That made its purported Full Sync comparison invalid. The corrected workflow measures the selected metadata/random-write/append/concurrent-upload cases without Full Sync, then runs a matched small sequential upload benchmark twice: once with `V_SFTP_BENCH_FULL_SYNC=false` and once through the default production `Open` path (Full Sync enabled). Both small-upload runs use the same benchmark selector, sizes, repetition count and CPU settings; the output names and artifact manifest distinguish the modes. This correction is committed on `workstream/storage-adapter`; the manual-only diagnostic has not yet been executed, so its runtime and benchmark output remain unqualified.

### Durability workflow validation follow-up

The first two pushes after the Full Sync diagnostic edit produced GitHub Actions runs with no jobs. Inspection of the committed workflow file at those revisions identified malformed duplicated shell-command content introduced during successive text edits; this was a workflow-definition failure, not a benchmark failure. The workflow has since been rewritten as a complete, clean file on `workstream/storage-adapter` (commit `a8b0c040219570a75e2270bc156ba24e11771def`). Its three benchmark steps now have distinct, matched Full Sync modes and the artifact manifest covers every generated output. The corrected workflow is manual-dispatch only; no run has yet validated its execution. The two earlier zero-job failures remain historical failed runs and must not be represented as successful tests.

The Couchbase directory-list benchmark selector was also tightened to `-run '^$' -bench '^BenchmarkFilesystemDirectoryList$'`. This explicitly suppresses ordinary tests and selects only the intended directory-list benchmark; the previous custom `-run=DirectoryListingBenchmarkNoTest` expression was unnecessary. The benchmark name and sparse-chunk lookup selector were checked against the actual test sources.

### Storage benchmark workflow repair

A subsequent selector edit to the Couchbase directory-list benchmark introduced malformed YAML block content because the edit operation interpreted the shell pattern's `$'` sequence as a replacement token, appending part of the previous file and truncating the command. The resulting push run failed before creating jobs; it did not execute or fail a benchmark. The storage workflow has now been rewritten in full (commit `9592f8b4934f28525b8cca242b211ebc20757502`) rather than patched in place. Its Couchbase directory-list and sparse-index selectors were checked against the actual benchmark function names, and the three jobs remain manually dispatched and independently timed. This clean rewrite still requires a manual run to qualify execution.


### Profiling artifact isolation correction

A final review found that the profiling workflow reused the same server resource-usage and commit-stat filenames for every profile case. Later cases could overwrite earlier measurements, making per-case comparisons incomplete even though the CPU and allocation profiles had distinct names. The workflow now assigns unique server resource, commit-stat, CPU-profile and allocation-profile paths to each case, including the separate concurrent-upload CPU and allocation runs. Its artifact manifest collects these per-case files by pattern. This is a source-level correction only; the manual profiling workflow still requires execution before its output is qualified.


### Namespace startup allocation qualification

The existing directory-list benchmark measures lookup/list latency after the engine is already open; it does not quantify the startup cost of loading a populated metadata namespace. A separate BenchmarkCompactFSEngineOpenNamespaceScale now pre-populates account volumes with 1,000, 10,000 and 100,000 entries, closes them, and measures repeated Engine.Open operations with Go allocation reporting. Dataset construction and engine close are outside the timed interval.

This is deliberately a bounded first scale gate. It reports Go heap allocation (B/op, allocs/op) and startup latency; it does not report process RSS, OS page-cache residency, or power-loss recovery. Those require separate process-level measurement and must not be inferred from Go benchmark allocations. The benchmark has its own manually dispatched compactfs-namespace-open job with a 35-minute external guard, so it cannot lengthen routine throughput or ordinary storage microbenchmarks.

**Qualification status:** source and workflow added on workstream/storage-adapter; the manual benchmark has not yet executed. CompactFS remains experimental and Couchbase Lite remains the production backend pending measured scale, durability, recovery, dependency and operational qualification.


## 23. First separated storage benchmark results (17 December 2026)

The first branch-triggered storage run is [run 50159697960](https://github.com/zharia/v-sftp/actions/runs/50159697960), on commit `be1c2c2e241ea3bb6499501ea7e24b12a07e69c7`. Three benchmark jobs completed successfully; the CompactFS directory-list job timed out after its external 20-minute guard. The overall workflow therefore concluded **failure**, despite the successful independent jobs. This was a real benchmark hang/timeout, not a workflow-definition or runner-provisioning failure.

### Couchbase Lite baseline

The Couchbase job passed, including storage operations, directory listing and sparse-index lookup. Representative medians across its three samples:

| Workload | Median latency | Allocation |
| --- | ---: | ---: |
| 4 KiB Full Sync write | 0.609 ms | 18,972 B / 134 allocs |
| 1 MiB Full Sync write | 2.018 ms | 24,153 B / 173 allocs |
| 4 KiB read | 2.958 µs | 1,024 B / 1 alloc |
| 1 MiB read | 21.478 µs | 1,024 B / 1 alloc |
| Namespace create | 1.371 ms | 46,184 B / 307 allocs |
| Cached directory list | 14.555 µs | 51,346 B / 26 allocs |
| Native-C document-fetch directory list | 13.895 µs | 51,380 B / 27 allocs |
| Per-child document-fetch directory list | 3.183 ms | 736,035 B / 5,939 allocs |

The sparse chunk lookup comparison is particularly stark: the sorted index measured approximately 16.46 ns/op versus 27.936 µs/op for a map scan (both zero allocations). This validates retaining the sorted index rather than reverting to a linear scan.

### CompactFS adapter microbenchmarks

The CompactFS adapter job passed. Representative medians:

| Workload | Median latency | Allocation |
| --- | ---: | ---: |
| 4 KiB write + local recoverable sync + close | 0.394 ms | 34,289 B / 349 allocs |
| 64 KiB write + local recoverable sync + close | 0.413 ms | 34,620 B / 349 allocs |
| 1 MiB write + local recoverable sync + close | 0.527 ms | 34,566 B / 349 allocs |
| 16 MiB write + local recoverable sync + close | 3.251 ms | 57,821 B / 567 allocs |
| 4 KiB read | 10.613 µs | 480 B / 5 allocs |
| 64 KiB read | 13.253 µs | 480 B / 5 allocs |
| 1 MiB read | 59.710 µs | 484 B / 5 allocs |
| 16 MiB read | 857.729 µs | 3,091 B / 20 allocs |
| Namespace write/stat/rename/remove | 0.424 ms | 36,007 B / 414 allocs |
| Concurrent 64 KiB upload | 0.643 ms | 77,737 B / 430 allocs |

These results are not a durability-equivalent comparison with Couchbase Full Sync. CompactFS's measured write path acknowledges recoverable local raw writeback before publication; Couchbase's production path includes Full Sync. The read paths also have materially different caching and I/O characteristics. Treat these figures as adapter microbenchmarks, not proof that CompactFS is a faster replacement.

### Namespace startup scale

The independent namespace-open job passed:

| Namespace entries | Median Engine.Open | Go heap allocation |
| ---: | ---: | ---: |
| 1,000 | 11.032 ms | 3.34 MB / 16,195 allocs |
| 10,000 | 64.861 ms | 25.50 MB / 125,301 allocs |
| 100,000 | 775.831 ms | 242.69 MB / 1,214,936 allocs |

At 100,000 entries, startup allocates approximately 2.43 kB per namespace entry and takes about 0.78 seconds on the benchmark runner. The growth is close to linear over the measured range. This is a material warning for the 1m/10m-file target: naive linear extrapolation would imply multi-gigabyte heap allocations at ten million entries, but that is a projection, not a measurement. Process RSS and resident index size remain unmeasured; a process-level benchmark is required before any capacity conclusion.

### Directory-list timeout — blocking issue

The CompactFS directory-list benchmark did not complete. It began the `entries-256` case and produced no timing line before the 20-minute guard terminated it (exit 124). The benchmark fixture creation had completed far enough to enter the timed benchmark, but the artifact contains no completed List measurement.

The exact cause is not yet proven. The boundary is suspicious: the adapter's `directoryPageSize` is 256 and the first fixture contains exactly 256 entries, so the first `List` call may be entering a non-terminating continuation-page loop at a full-page boundary. This is a hypothesis, not a confirmed CompactFS defect. The next engineering step is a targeted pagination test for 0, 1, 255, 256, 257 and multiple-page directory sizes, with cursor-progress assertions and a bounded context. Do not suppress the failure by reducing the benchmark dataset or silently lowering the page size.

### Run disposition

- Couchbase storage, directory and sparse-index jobs: **passed**.
- CompactFS adapter storage microbenchmarks: **passed**.
- CompactFS namespace startup scale: **passed**.
- CompactFS directory listing: **timed out; blocking defect investigation**.
- Durability diagnostics and profiling diagnostics: no completed run evidence was available in the run inspected here; their outputs are not inferred from the storage run.
- CompactFS remains experimental. Couchbase Lite remains the production backend. No migration decision is justified by these results.


### Pagination regression isolation added

A targeted `TestFilesystemListPaginationBoundaries` now exercises 0, 1, 255, 256, 257, 512 and 513 entries, using a five-second context deadline and asserting exact entry counts. This covers empty, partial-page, exact-page and multi-page boundaries without allowing a cursor loop to hang the test process indefinitely. The storage workflow's path filter now includes CompactFS adapter source and test changes, so future pagination fixes automatically rerun the storage qualification suite.

**Status:** regression test committed; execution result is pending. The directory-list timeout remains open until this test runs and the underlying cause is fixed. No reduction of the benchmark dataset or page size has been used to conceal the failure.


## 24. Durability and profiling diagnostic results (17 December 2026)

The separated diagnostics did execute successfully:

- [Durability diagnostics run 50159705007](https://github.com/zharia/v-sftp/actions/runs/50159705007) — passed.
- [Profiling diagnostics run 50159711829](https://github.com/zharia/v-sftp/actions/runs/50159711829) — passed.

### Full Sync cost isolation

The matched small-upload measurements were performed in one job on the same runner and Go process configuration. Medians across the three repetitions:

| Upload size | Full Sync disabled | Full Sync enabled | Enabled/disabled latency |
| ---: | ---: | ---: | ---: |
| 4 KiB | 0.662 ms | 1.253 ms | 1.89x |
| 64 KiB | 0.874 ms | 1.441 ms | 1.65x |

Allocations were nearly unchanged (31 allocs/op in both modes); bytes/op increased modestly with Full Sync. This points to commit/sync latency rather than Go allocation pressure as the principal cost in these small sequential upload cases. The result is consistent with Full Sync being a material contributor, but it is not a justification to disable Full Sync: the faster mode deliberately weakens the acknowledgement durability boundary.

The no-Full-Sync diagnostic suite also completed metadata, random-offset write, append and concurrent-upload cases. Those workloads are diagnostic only and are not directly comparable with the Full Sync upload figures because their operation mixes differ.

### CPU and allocation profiles

The profiling job passed and produced per-case client/server profiles and resource summaries. The strongest preliminary observations:

- 16 MiB upload measured 124.33 MB/s in the short profiling run; download measured 358.90 MB/s. Profiling instrumentation and three-iteration sampling make these diagnostic figures, not replacements for the dedicated throughput workflow.
- In the concurrent-upload server CPU profile, `runtime.cgocall` accounted for approximately 56% of sampled CPU time. The server's Couchbase C API boundary is therefore a high-value target for subsequent profiling, especially transaction batching and call frequency.
- The client-side concurrent profile was dominated by syscall/SSH channel write paths, rather than an obvious single application-level allocator.
- Metadata CPU profiles collected only 10–30 ms of samples and are too small for reliable attribution. Do not draw fine-grained conclusions from them.
- Allocation profiles were captured at high sampling fidelity for several cases. Their results are available in the run artifact; this workflow's profiling overhead is intentionally not used as a throughput score.

These profiles suggest two distinct optimisation tracks: reduce avoidable C API crossings/transaction overhead in the storage path, and inspect SSH channel/syscall costs in the transfer path. The evidence does not yet isolate a specific code-level change worth making, so no speculative optimisation has been applied.

### Broader CI after pagination test addition

The pagination test commit triggered the existing acceptance matrix. At the time of this documentation update, integration, end-to-end and FUSE acceptance had completed successfully; container, Kubernetes deployment and core CI were still running. The storage benchmark rerun was also still in progress. These in-progress runs are not counted as passes.

### Current engineering disposition

1. Keep Couchbase Lite Full Sync enabled for production; quantify and optimise the cost without silently weakening durability.
2. Keep CompactFS experimental. Its 100k-entry startup allocation is a significant scaling warning and its directory-list timeout remains unresolved.
3. Investigate the 256-entry pagination boundary with the newly added bounded regression test before changing the adapter's page traversal.
4. Use the successful profiling evidence to guide targeted C API and SSH-path investigation; avoid broad optimisation based on short, noisy profiles.


## 25. Pagination regression test and benchmark rerun (18 December 2026)

The pagination-boundary regression test has now executed in core CI on commit `4b323be576553b0aa588230b0abfbb097e3b6e7b`:

- [Core CI run 50165628761](https://github.com/zharia/v-sftp/actions/runs/50165628761) — **passed**.
- `go test -short ./...` passed, including `internal/storage/compactfs`.
- `go test -race ./internal/storage/compactfs` passed.
- `go vet ./...` and `go build ./...` passed.

The test covers 0, 1, 255, 256, 257, 512 and 513 entries with a five-second context and exact result-count assertions. This establishes that the adapter's `List` pagination returns correctly at these boundaries in the unit-test configuration. It does **not** establish why the standalone directory-list benchmark times out.

The branch-triggered storage rerun is [run 50165671504](https://github.com/zharia/v-sftp/actions/runs/50165671504), commit `ea8a64d3fc6466ce89fc0440fd2c5e881b14866f`. Its outcomes:

- Couchbase Lite storage/index benchmarks — **passed**.
- CompactFS adapter storage benchmarks — **passed**.
- CompactFS namespace startup allocation scaling — **passed**.
- CompactFS directory-list latency — **failed by external timeout (exit 124)**.

The directory job spent its 20-minute allowance without producing a benchmark result line; the only emitted benchmark case was `entries-256`. Importantly, the Go test process emits no progress marker that proves whether it stalled while constructing the fixture or inside the timed `Filesystem.List` loop. The successful bounded unit test means the earlier cursor-loop hypothesis is no longer sufficient to explain the failure. The failure is now classified more narrowly as an **unlocalised benchmark stall**, not a confirmed pagination defect.

The broader acceptance matrix triggered by the test commit completed successfully: container acceptance, Kubernetes build/schema validation, live Kubernetes deployment and backup/restore, end-to-end acceptance, FUSE acceptance, integration tests, and core CI all passed. These successes do not override the independently failing directory benchmark.

### Next diagnostic action

Instrument the directory benchmark's setup and timed phases separately, and run a single bounded preflight listing before benchmark calibration. Use a bounded context and explicit fixture-progress diagnostics so the next CI artifact identifies whether time is spent populating entries, performing the first listing, or repeating the timed operation. Preserve both the 256- and 5,000-entry cases; do not reduce the fixture or silently treat timeout as a pass.

### Disposition

The pagination boundary regression test is **passing**. The directory-list benchmark remains **unqualified** because its 20-minute timeout persists and the stalled phase is not yet identified. Couchbase Lite with Full Sync remains production; CompactFS remains experimental. No durability policy or production backend decision changes.


### Benchmark stall instrumentation added

Commit `6fef752d0acbb6158937b9ce5343cfb8e4b66727` adds explicit phase markers to the directory benchmark: engine open, fixture population progress, preflight listing, and completion of the preflight. It also bounds fixture setup to three minutes and each listing call to 30 seconds. The fixture sizes remain unchanged (256 and 5,000 entries).

This is diagnostic instrumentation, not a claimed fix. The next branch-triggered storage run must identify the last emitted phase before the benchmark can be classified as a setup stall or a listing stall. The new CI result is pending.

The phase-marker implementation was committed in two steps: `6fef752d0acbb6158937b9ce5343cfb8e4b66727` introduced the diagnostics and `ca931454eb0221f7a0bd929aea3c8cf86445f38c` corrected the marker line endings so each phase is independently visible in Actions logs. The storage rerun on the first commit is still running; a second run for the corrected commit is queued. Neither is counted as a pass.


### Benchmark harness correction (18 December 2026)

Inspection of the Go benchmark lifecycle identified a credible source of the prolonged stall: Go may rerun a benchmark function with increasing `b.N` during calibration. This benchmark creates its directory fixture inside the benchmark function, so calibration can repeatedly reconstruct the 256- or 5,000-entry namespace before measuring the listing operation. The earlier timeout therefore cannot be attributed to `Filesystem.List` alone.

The storage workflow now invokes the directory benchmark with `-benchtime=1x -count=3`. This disables iterative calibration while retaining three independent measured samples. Fixture construction and preflight validation remain outside the timed region; explicit phase markers and per-operation context deadlines remain enabled. The benchmark still validates exact listing counts at both fixture sizes.

This is a measurement-harness correction, not a CompactFS implementation change. The new workflow result is pending. If it completes, its single-operation samples should be interpreted as diagnostic latency observations, not as a fully calibrated throughput benchmark. A later steady-state benchmark can reuse a fixture created once per process if finer statistical precision is required.


### Correct benchmark lifecycle with Go 1.25

The benchmark has been changed to use Go's `testing.B.Loop` API (available in the repository's Go 1.25 toolchain). Fixture creation and preflight validation now execute once per benchmark sample, before the calibrated loop begins. The measured loop repeatedly lists the same 256- or 5,000-entry directory, allowing normal `-benchtime=300ms -count=3` calibration without rebuilding the fixture for every calibration attempt.

The workflow was also reconstructed after an earlier automated edit malformed the YAML command block. The current definition uses folded YAML shell commands, explicit output files and artifact paths without shell pipelines; this keeps the full benchmark output available both in the job log and as an artifact. The Couchbase benchmark outputs are consolidated into one artifact file. The CompactFS adapter benchmark selector uses a character class to select Write, Read, Namespace and ConcurrentUpload benchmark families while excluding DirectoryList.

The corrected benchmark source commit is `add64c055789fd6adb42e3467c9c63208cccd3e2`. The workflow reconstruction and artifact correction are `ca58b284674891ef8918f7a7a49d36eb65e395b0` and `eaf371955d87c41f606e9f836da0b480534ecfcb`. CI results for this final workflow revision are pending; earlier timeout results remain valid for the earlier benchmark implementation only.


### Expanded pagination assertions and final benchmark workflow

The pagination regression now checks not merely the result count but also that every expected filename appears exactly once. Coverage extends through 1,025 entries, exercising four full 256-entry pages plus a trailing entry. The per-case deadline was raised to ten seconds to accommodate the larger fixture without making a stalled cursor unbounded.

The storage workflow has been reconstructed as valid, independently logged benchmark steps with separate artifacts. The corrected workflow run is [#50176046169](https://github.com/zharia/v-sftp/actions/runs/50176046169), on commit `434211bf7f27ce5cd9749eb6ac3b84ec8a8df28b`. It is running all four benchmark jobs against the `B.Loop` implementation. The latest expanded pagination test is commit `eb5956cc02af9f648ab305677de108abbbc01564`; its CI is pending/running separately. No new benchmark measurements are asserted until the jobs finish.



### Directory benchmark timer lifecycle correction (18 December 2026)

The first Go 1.25 `B.Loop` reruns did not reach a measured listing iteration. Both runs completed fixture creation and the preflight `Filesystem.List` at 256 and 5,000 entries, then failed with:

```
benchmark.go:412: B.Loop called with timer stopped
```

The benchmark explicitly called `b.StopTimer()` before populating the fixture and did not restart the timer before entering `b.Loop()`. The Go benchmark API requires the timer to be running when `B.Loop` is first called. This is a benchmark-harness lifecycle error; it is not evidence of a CompactFS pagination stall. The successful preflight lists also show that the first listing completed for both fixture sizes in these runs.

Commit `3df4e2f3ea440d34309202d99fe394da75ab48c1` adds the missing `b.StartTimer()` immediately after setup and preflight validation, before the calibrated loop. The fixture remains outside the measured interval; the 256- and 5,000-entry cases, exact result-count checks, three samples and 300 ms target duration remain unchanged.

**CI status:** storage benchmark run [50183600945](https://github.com/zharia/v-sftp/actions/runs/50183600945) was queued when this note was written. No new directory-list latency or allocation result is claimed until that run completes.

The expanded pagination regression on commit `eb5956cc02af9f648ab305677de108abbbc01564` passed Core CI, integration, end-to-end, FUSE, container, Kubernetes validation and live Kubernetes backup/restore acceptance. The storage benchmark workflow on that commit failed only in the directory benchmark harness with the timer-state error above; its other three benchmark jobs passed.

**Disposition:** the directory-list benchmark is still unqualified pending the timer fix run. The prior timeout should no longer be described as evidence of a stuck `List` implementation: the phase-marker artifacts show preflight listing completed, and the subsequent failure is explicit. Couchbase Lite with Full Sync remains the production backend; CompactFS remains experimental.


## 26. Corrected directory benchmark and refreshed storage measurements (18 December 2026)

The timer lifecycle correction in commit `3df4e2f3ea440d34309202d99fe394da75ab48c1` has now passed the complete storage benchmark workflow:

- [Storage backend benchmarks run 50183600945](https://github.com/zharia/v-sftp/actions/runs/50183600945) — **passed**, all four jobs.
- CompactFS directory-list latency and allocations — **passed**.
- CompactFS adapter storage benchmarks — **passed**.
- CompactFS namespace startup allocation scaling — **passed**.
- Couchbase Lite storage and index benchmarks — **passed**.

The broader acceptance workflows on the same commit also completed successfully: Core CI, integration, end-to-end, kernel-mounted FUSE, container deployment, Kubernetes deployment validation, and live Kubernetes deployment plus backup/restore.

### CompactFS directory listing

The corrected benchmark retained both fixture sizes (256 and 5,000 entries), preflight validation, exact result-count assertions, three calibrated samples and a 300 ms target duration. Median results:

| Entries | Median latency | Bytes/op | Allocs/op |
| ---: | ---: | ---: | ---: |
| 256 | 112.898 µs | 147,870 | 177 |
| 5,000 | 4.898 ms | 4,673,936 | 4,949 |

The 5,000-entry list allocates approximately 935 bytes and one Go allocation per returned entry. Latency scales by approximately 43.4x when the entry count scales by 19.5x; this is broadly linear, with some additional per-page and result-slice overhead. The allocation volume is nevertheless material and warrants targeted profiling before the adapter is accepted for large directories.

The benchmark's preflight list completed for both fixture sizes, and the measured loop completed all three samples. This closes the previous directory-list benchmark stall investigation: the original timeout was caused by benchmark lifecycle/setup behaviour, followed by the stopped-timer misuse of `B.Loop`, not by a demonstrated non-terminating pagination cursor. The independent pagination regression still checks exact names, no duplicates and no omissions through 1,025 entries.

### Refreshed CompactFS adapter microbenchmarks

Representative medians from the same run:

| Workload | Median latency | Bytes/op | Allocs/op |
| --- | ---: | ---: | ---: |
| 4 KiB write + local recoverable sync + close | 594.510 µs | 34,311 | 349 |
| 64 KiB write + local recoverable sync + close | 575.986 µs | 34,602 | 349 |
| 1 MiB write + local recoverable sync + close | 663.901 µs | 34,646 | 349 |
| 16 MiB write + local recoverable sync + close | 3.579 ms | 52,593 | 540 |
| 4 KiB read | 8.095 µs | 480 | 5 |
| 64 KiB read | 10.183 µs | 481 | 5 |
| 1 MiB read | 45.647 µs | 482 | 5 |
| 16 MiB read | 669.213 µs | 3,102 | 20 |
| Namespace write/stat/rename/remove | 475.687 µs | 36,037 | 415 |
| Concurrent 64 KiB upload | 720.845 µs | 77,634 | 428 |

These are refreshed measurements on the CompactFS benchmark runner and should not be directly differenced against the earlier run's different runner/hardware. They remain local-recoverable-writeback measurements, not durability-equivalent replacements for Couchbase Full Sync.

### Namespace startup

| Namespace entries | Median Engine.Open | Go heap allocation |
| ---: | ---: | ---: |
| 1,000 | 9.948 ms | 3.34 MB / 16,194 allocs |
| 10,000 | 54.321 ms | 25.50 MB / 125,308 allocs |
| 100,000 | 669.888 ms | 242.69 MB / 1,214,946 allocs |

The 100,000-entry startup allocation remains approximately 2.43 kB per namespace entry. Process RSS and resident index size remain unmeasured.

### Couchbase baseline refresh

The Couchbase jobs passed. The cached directory-list median was approximately 21.524 µs (51,346 B, 26 allocs); the native-C document-fetch variant was approximately 20.478 µs (51,389 B, 27 allocs). The per-child document-fetch variant was approximately 4.056 ms (736,032 B, 5,939 allocs). These are not an apples-to-apples comparison with the CompactFS 256- and 5,000-entry datasets: the Couchbase benchmark fixture and cache path differ. Do not claim a direct speed ratio from these figures.

The Full Sync Couchbase write medians in this run were approximately 638.021 µs for 4 KiB and 2.380 ms for 1 MiB. CompactFS's local recoverable sync boundary is still weaker/different; no durability-normalised write comparison is established.

### Updated disposition

1. The directory benchmark harness is now functioning and its results are reproducible enough for an initial allocation/latency baseline.
2. CompactFS directory listing is broadly linear over the measured 256-to-5,000 range, but its per-entry allocation cost deserves profiling and likely optimisation.
3. Namespace startup allocation remains a significant scaling concern at 100k entries.
4. Process-level RSS, power-loss recovery, crash consistency, and durability-equivalent comparison remain open.
5. Couchbase Lite with Full Sync remains the production backend. CompactFS remains experimental; this successful benchmark run does not qualify a migration.


### Directory-list allocation reduction candidate

After the successful 5,000-entry measurement, inspection of the adapter identified repeated formatting of the same parent inode identifier for every returned child, plus avoidable result-slice growth. Commit `cf4315b6fb31da990b1b38e1c4b2957c508d8d95` caches the parent ID once per `List` call and reserves the result slice from the first returned page. Entry IDs, names, metadata values, pagination and the public storage contract are unchanged.

This is a deliberately small allocation optimisation. Its effect is not yet qualified; the storage benchmark rerun and full acceptance matrix for this commit are pending. Retain the prior 5,000-entry result (4.898 ms, 4,673,936 B/op, 4,949 allocs/op) as the baseline until the new artifacts are inspected.

## 27. Directory-list allocation optimisation result (18 December 2026)

The allocation optimisation in `cf4315b6fb31da990b1b38e1c4b2957c508d8d95` has now passed the complete acceptance matrix and the refreshed storage benchmark workflow:

- [Storage backend benchmarks run 50184582421](https://github.com/zharia/v-sftp/actions/runs/50184582421) — **passed**, all four benchmark jobs.
- [Core CI run 50184582450](https://github.com/zharia/v-sftp/actions/runs/50184582450) — **passed**.
- [Integration run 50184582331](https://github.com/zharia/v-sftp/actions/runs/50184582331) — **passed**.
- [FUSE acceptance run 50184582364](https://github.com/zharia/v-sftp/actions/runs/50184582364) — **passed**.
- [End-to-end acceptance run 50184582513](https://github.com/zharia/v-sftp/actions/runs/50184582513) — **passed**.
- [Container acceptance run 50184582464](https://github.com/zharia/v-sftp/actions/runs/50184582464) — **passed**.
- [Kubernetes validation run 50184582458](https://github.com/zharia/v-sftp/actions/runs/50184582458) — **passed**.
- [Live Kubernetes deployment and backup/restore run 50184582462](https://github.com/zharia/v-sftp/actions/runs/50184582462) — **passed**.

### Directory-list benchmark observations

Artifact `compactfs-directory-benchmarks-cf4315b6fb31da990b1b38e1c4b2957c508d8d95` reports:

| Entries | Sample latency | Bytes/op | Allocs/op |
| ---: | ---: | ---: | ---: |
| 256 | 96.384 µs | 99,147 | 169 |
| 256 | 95.870 µs | 99,148 | 169 |
| 256 | 94.284 µs | 99,149 | 169 |
| 5,000 | 4.869 ms | 4,527,158 | 4,942 |

For 256 entries, the three-sample median is 95.870 µs, 99,148 B/op and 169 allocs/op. Against the prior 112.898 µs, 147,870 B/op and 177 allocs/op baseline, this is approximately 15.1% lower latency, 32.9% fewer allocated bytes and 4.5% fewer allocations.

The 5,000-entry result is one reported calibrated benchmark aggregate, not three independent samples. Relative to the earlier three-sample median of 4.898 ms, 4,673,936 B/op and 4,949 allocs/op, it indicates approximately 0.6% lower latency, 3.1% fewer allocated bytes and 0.1% fewer allocations. Treat this as directional evidence only; it does not establish a statistically robust improvement at 5,000 entries. The benchmark runner reports AMD EPYC 9V74 for this artifact; comparisons should remain within this benchmark context and be repeated before stronger claims.

The optimisation is therefore useful at the 256-entry case, while its benefit at 5,000 entries is modest. The dominant per-entry metadata/result allocation cost remains. The next investigation should profile allocations within the timed `Filesystem.List` path and distinguish CompactFS page materialisation from V-SFTP metadata conversion and result construction. Avoid broad changes until that attribution is available.

### Updated disposition

The code change is accepted as a semantics-preserving optimisation: all eight functional, protocol, deployment and benchmark workflows passed. It does not resolve the larger namespace-residency concern: the prior 100,000-entry `Engine.Open` result remains approximately 242.69 MB of Go heap allocation, and process RSS remains unmeasured.

Couchbase Lite with Full Sync remains the production backend. CompactFS remains experimental pending durability-equivalent testing, crash/power-loss qualification, process RSS and large-namespace scaling, dependency/security review, and paired end-to-end benchmarks using identical acknowledgement durability boundaries.

## 28. Isolating directory-list allocation stages

The first post-optimisation measurements show a clear allocation reduction for 256 entries but only a modest directional change at 5,000 entries. To identify where the remaining per-entry cost originates, a focused benchmark has been added in commit `d83cd5f95fba8f6b77824790ccac792028008834`.

The new `BenchmarkCompactFSDirectoryListStages` uses one prebuilt 5,000-entry namespace and measures three paths independently:

1. **RawPageTraversal** — repeated `core.Access.ReadDirectory` pagination without adapter conversion.
2. **MetadataConversion** — conversion of preloaded `meta.Entry` values into `storage.Entry` values, excluding page reads.
3. **FullAdapterList** — the public `Filesystem.List` operation, including path resolution, page traversal and conversion.

Fixture creation and flattening of the source metadata are outside each timed loop. Each stage reports Go allocations and uses the same namespace. The storage workflow now includes this benchmark alongside the existing 256- and 5,000-entry end-to-end list cases (workflow revision `fabeae6fd91aa6605286194ed81cd014860f672b`).

**CI status at documentation time:** the new code commit's core, end-to-end and live Kubernetes acceptance workflows were running; Kubernetes deployment validation was queued. The storage benchmark workflow triggered by the workflow revision had not yet been confirmed complete. No stage-level allocation result is claimed until its artifact is inspected.

The next decision is evidence-led: if raw page traversal dominates, investigate CompactFS page materialisation/index representation; if conversion dominates, reduce adapter-side per-entry formatting/allocation without changing metadata semantics; if the difference is mostly in full-list overhead, inspect path resolution and pagination coordination. Do not trade away complete enumeration or metadata fidelity for a lower allocation count.

### Workflow correction note

The first workflow-file update for the stage benchmark was malformed by the file-edit operation and produced an immediate failed workflow-dispatch record with no jobs: [run 50186090373](https://github.com/zharia/v-sftp/actions/runs/50186090373). This was a workflow-definition failure, not a benchmark or test failure. The workflow has since been restored from the last valid revision and the benchmark selector verified in the branch file at commit `d16017823b47d7e0898af6c22dd989992f859860`. The corrected storage run must complete before the stage measurements are accepted.

## 29. Latest benchmark results and comparison status (18 December 2026)

The repaired workflow completed successfully: [storage benchmark run 50186187982](https://github.com/zharia/v-sftp/actions/runs/50186187982). All four benchmark jobs passed and uploaded their artifacts. The earlier malformed-workflow runs are superseded by this successful run.

### Same-CPU-model storage measurements

The Couchbase storage artifact and CompactFS adapter storage artifact both report an Intel Xeon 6975P runner. They are separate GitHub-hosted jobs, however, not a single paired run on one physical runner. Their results are useful as a controlled runner-class comparison, not a definitive same-run head-to-head.

| Operation | Couchbase Lite median | CompactFS median | Raw result |
| --- | ---: | ---: | --- |
| 4 KiB write | 396.371 µs | 211.157 µs | CompactFS ~1.88x faster |
| 1 MiB write | 2.142 ms | 400.349 µs | CompactFS ~5.35x faster |
| 4 KiB read | 1.673 µs | 3.217 µs | Couchbase ~1.92x faster |
| 1 MiB read | 35.943 µs | 38.970 µs | Couchbase ~1.08x faster |

The write numbers are **not durability-equivalent**: Couchbase uses Full Sync; CompactFS calls its local recoverable `Writer.Sync` boundary followed by `Close`. Thus the table reports measured latency, not a valid claim that CompactFS is faster at equal durability. The read workloads use matching payload sizes and full-file `ReadAt` operations; Couchbase is faster in both measured sizes, though the 1 MiB difference is small.

### Directory listing

The latest Couchbase directory artifact reports 18.852 µs for the native-C document-fetch path at 256 entries (median of three) and 3.362 ms for the per-child document-fetch path. The cached root benchmark reports 20.241 µs at 256 entries.

The latest CompactFS directory artifact reports 97.105 µs at 256 entries and 3.704 ms at 5,000 entries. Its runner reports AMD EPYC 7763, whereas the Couchbase directory job reports Intel Xeon 6975P. These figures are not a valid direct speed ratio. The two backends also do not yet share an identical directory fixture and cache state.

The CompactFS 5,000-entry stage benchmark now ran successfully:
- Raw page traversal: median 1.556 ms.
- Metadata conversion of preloaded entries: median 696.921 µs.
- Full adapter `List`: median 3.699 ms.

This indicates that page traversal and conversion account for a substantial portion of the measured work, with additional cost in the complete adapter path. It does not establish a cross-backend result.

### Current conclusion

- **Reads:** Couchbase Lite is faster in the current matching-size measurements.
- **Writes:** CompactFS has substantially lower measured latency, but the durability boundaries differ; no equal-durability winner is established.
- **Directory listing:** Couchbase's current measurements are lower, but the runner and fixture differences prevent a defensible head-to-head claim.
- **Overall:** no winner can yet be declared.

The next benchmark revision must execute both adapters sequentially in one workflow job on the same runner, with identical payloads, directory fixtures, cache state, and iteration methodology. The write comparison must expose equivalent durable acknowledgement boundaries; until that is implemented, write results must remain explicitly labelled as different durability levels. No backend migration decision follows from this run.


## 30. Same-runner paired benchmark results (18 December 2026)

The paired benchmark job completed successfully on commit `d494682e11fd932ad683551b48ab5b69095431ce`: [storage benchmark run 50187446726](https://github.com/zharia/v-sftp/actions/runs/50187446726). All five jobs passed. The paired artifact ran both implementations sequentially on the same AMD EPYC 7763 runner using Go 1.25.0, five samples per workload and one benchmark CPU.

### Paired storage latency

Medians below are calculated from the five raw benchmark samples in artifact `paired-storage-comparison-d494682e11fd932ad683551b48ab5b69095431ce`.

| Operation | Couchbase Lite | CompactFS | Faster measured path |
| --- | ---: | ---: | --- |
| 4 KiB write | 787.513 µs | 604.612 µs | CompactFS, 1.30x |
| 1 MiB write | 2.886 ms | 695.264 µs | CompactFS, 4.15x |
| 4 KiB read | 3.812 µs | 8.287 µs | Couchbase, 2.17x |
| 1 MiB read | 43.348 µs | 49.336 µs | Couchbase, 1.14x |

This paired run confirms the direction of the earlier separate-runner measurements: CompactFS has lower measured write latency; Couchbase Lite has lower measured read latency. The write comparison is still not durability-equivalent. Couchbase acknowledges through its Full Sync close path. CompactFS calls its local recoverable `Writer.Sync` and then closes/publishes the adapter's temporary inode; this does not establish that the same data has been drained through `Engine.SyncBackend` to the immutable-object backend. Therefore the write ratios are observed latency differences, not an equal-durability performance verdict.

### Paired 256-entry directory listing

| Backend | Median | Bytes/op | Allocs/op |
| --- | ---: | ---: | ---: |
| Couchbase Lite | 31.094 µs | 51,346 | 26 |
| CompactFS | 95.798 µs | 99,146 | 169 |

Couchbase's measured listing path is approximately 3.08x faster in this run. The runner and entry count are now matched, but the cache state is not: Couchbase explicitly benchmarks its process-local cached listing path; CompactFS invokes its public `List` path after a preflight list and does not use the same cache implementation. Treat this as a comparison of the current adapter paths, not a cache-neutral engine comparison.

### Decision from the paired run

- **Write latency:** CompactFS wins on the measured local-recoverable acknowledgement path (1.30x at 4 KiB; 4.15x at 1 MiB). This is not yet a same-durability win over Couchbase Full Sync.
- **Read latency:** Couchbase Lite wins at both payload sizes (2.17x at 4 KiB; 1.14x at 1 MiB).
- **Directory listing:** Couchbase Lite wins on the currently measured public paths (3.08x), with cache-state qualification.
- **No single overall winner:** workload mix determines the raw latency outcome, and the write durability boundary remains unequal.

The next benchmark change should make the CompactFS write case measure the same acknowledgement boundary as the production Couchbase Full Sync path, including backend drain where required, and should align directory cache semantics. Until then, the existing Couchbase Lite backend remains production; no migration is justified by the raw write figures alone.


## 31. Paired write benchmark with CompactFS backend sync (18 December 2026)

The repaired paired workflow passed: [storage benchmark run 50188226119](https://github.com/zharia/v-sftp/actions/runs/50188226119), commit `2259a5602edd94bac77f8a008aa5a1e554a70e78`. All five jobs passed. The paired job ran both implementations sequentially on the same Intel Xeon 6975P-C runner, Go 1.25.0, five samples per benchmark and one benchmark CPU.

### Write latency at the stronger CompactFS boundary

Medians are calculated from the five raw samples in artifact `paired-storage-comparison-2259a5602edd94bac77f8a008aa5a1e554a70e78`.

| Operation | Couchbase Lite Full Sync | CompactFS local recoverable sync | CompactFS + `Engine.SyncBackend` |
| --- | ---: | ---: | ---: |
| 4 KiB write | 421.876 µs | 205.685 µs | 379.222 µs |
| 1 MiB write | 2.196 ms | 409.257 µs | 593.316 µs |

At the stronger CompactFS boundary, CompactFS remains faster in this run:
- 4 KiB: **1.11x faster** than Couchbase Lite Full Sync.
- 1 MiB: **3.70x faster** than Couchbase Lite Full Sync.

The backend drain increases CompactFS latency relative to its local-recoverable acknowledgement path, as expected, but does not erase its measured write advantage. This is now a substantially stronger comparison than the earlier local-only numbers. It is still a comparison of the implemented acknowledgement paths rather than a formal proof of identical crash/power-loss durability guarantees: Couchbase Full Sync and CompactFS `SyncBackend` have different storage engines and persistence contracts. The result supports a real performance advantage at the stronger CompactFS boundary, subject to that distinction.

### Paired read and directory results

| Operation | Couchbase Lite median | CompactFS median | Faster |
| --- | ---: | ---: | --- |
| 4 KiB read | 1.711 µs | 3.175 µs | Couchbase, 1.86x |
| 1 MiB read | 37.284 µs | 40.809 µs | Couchbase, 1.09x |
| 256-entry listing | 20.494 µs | 71.621 µs | Couchbase, 3.50x |

The directory comparison still uses different cache paths: Couchbase's process-local cached listing and CompactFS's public list operation. It is a useful comparison of the present adapter paths, not a cache-neutral storage-engine comparison.

### Benchmark selection correction

The paired workflow's first CompactFS benchmark selector also matched the `WriteBackendSync` benchmark because Go's benchmark regular expressions are applied component-wise across slash-separated benchmark names. The backend-synced measurements therefore appeared twice in the raw artifact. The explicit second invocation is the authoritative five-sample series used above. The selector has since been anchored to the exact `BenchmarkCompactFSAdapterWrite` and `BenchmarkCompactFSAdapterRead` root names, preventing the duplicate run in subsequent comparisons.

### Updated performance conclusion

- **Writes:** CompactFS is faster at both tested sizes, even with `Engine.SyncBackend` included.
- **Reads:** Couchbase Lite is faster at both tested sizes, though the 1 MiB gap is modest.
- **Directory listing:** Couchbase Lite is materially faster on the current measured adapter paths.
- **Overall:** the measured result now favours CompactFS for write-heavy workloads and Couchbase Lite for read/list-heavy workloads. A single winner depends on the actual workload mix; the write advantage is no longer explainable solely by omitting CompactFS backend drain.

No migration is made on this benchmark alone. The next useful comparison is a workload-weighted mixed-operation benchmark using the same fixture and a defined persistence boundary, rather than further isolated microbenchmarks.


## 32. CompactFS directory-list cache parity (18 December 2026)

The adapter previously measured CompactFS directory listing without the process-local listing cache used by Couchbase Lite. That comparison therefore mixed a warm Couchbase cache hit with a CompactFS directory traversal.

Commit `8e11633cd0226be65932080282557018f79ab011` adds a bounded process-local LRU directory-list cache to the CompactFS adapter, using the same limits as Couchbase Lite:

- 512 directory listings maximum.
- 4,096 entries per listing.
- 16,384 cached entries total.
- One-second TTL.
- Defensive slice copies on cache insertion and retrieval.
- Epoch-based stale-fill rejection.
- Conservative global invalidation before and after namespace mutations.

The cache is deliberately disposable and is not persisted. CompactFS directory listings larger than 4,096 entries bypass the cache, matching the Couchbase policy. The existing 256-entry paired directory benchmark performs a preflight listing before timing, so subsequent timed iterations exercise the warm-cache path.

Focused unit tests cover copy isolation, invalidation epochs and the per-listing size bound. The implementation and refreshed paired benchmark have now passed; see section 33 for the measured results.

This closes the principal cache-state mismatch in the 256-entry directory comparison. It does **not** make all caching behaviour identical: Couchbase Lite retains its separate child-entry lookup cache, while CompactFS path resolution continues through `core.ResolvePath`; CompactFS decoded read caching also remains disabled. Read and directory results must therefore be interpreted according to the specific cache path measured. Do not infer that the storage engines have equivalent internal cache architectures.


## 33. Directory-cache parity and refreshed paired results (18 December 2026)

The cache implementation and its focused tests passed the complete validation matrix on commit `068b8d1519f0e1f5039d553c2aa532bb3f4e54ae`:

- [Core CI run 50190119530](https://github.com/zharia/v-sftp/actions/runs/50190119530) — passed.
- [Storage benchmark run 50190119509](https://github.com/zharia/v-sftp/actions/runs/50190119509) — all five benchmark jobs passed.
- [Integration run 50190119670](https://github.com/zharia/v-sftp/actions/runs/50190119670) — passed.
- [FUSE acceptance run 50190119684](https://github.com/zharia/v-sftp/actions/runs/50190119684) — passed.
- [Container acceptance run 50190119783](https://github.com/zharia/v-sftp/actions/runs/50190119783) — passed.
- [Live Kubernetes acceptance run 50190119717](https://github.com/zharia/v-sftp/actions/runs/50190119717) — passed.
- [Kubernetes validation run 50190119541](https://github.com/zharia/v-sftp/actions/runs/50190119541) — passed.
- [OpenSSH end-to-end run 50190119736](https://github.com/zharia/v-sftp/actions/runs/50190119736) — passed.

The paired benchmark ran both adapters sequentially on the same AMD EPYC 9V74 runner, Go 1.25.0, one benchmark CPU and five samples per workload. Medians below are calculated from the raw output in artifact `paired-storage-comparison-068b8d1519f0e1f5039d553c2aa532bb3f4e54ae`.

### Paired operation results

| Operation | Couchbase Lite | CompactFS | Faster measured path |
| --- | ---: | ---: | --- |
| 4 KiB write, local recoverable sync | 1.256 ms | 0.724 ms | CompactFS, 1.73x |
| 1 MiB write, local recoverable sync | 5.016 ms | 0.642 ms | CompactFS, 7.81x |
| 4 KiB read | 4.044 µs | 8.131 µs | Couchbase, 2.01x |
| 1 MiB read | 40.653 µs | 45.368 µs | Couchbase, 1.12x |
| 256-entry warm directory listing | 21.468 µs | 14.358 µs | CompactFS, 1.50x |

The directory listing paths now both exercise their process-local warm caches. CompactFS reports 49,465 B/op and 8 allocs/op, compared with Couchbase Lite's 51,346 B/op and 26 allocs/op. This is a measured adapter-path result with aligned warm-cache state and the same 256-entry fixture; it is not proof that the underlying cache implementations are otherwise identical.

### Stronger CompactFS backend-sync boundary

The separately invoked `BenchmarkCompactFSAdapterWriteBackendSync` samples produce these medians:

| Operation | Couchbase Lite Full Sync | CompactFS + `Engine.SyncBackend` | Faster measured path |
| --- | ---: | ---: | --- |
| 4 KiB write | 1.256 ms | 2.557 ms | Couchbase, 2.04x |
| 1 MiB write | 5.016 ms | 3.048 ms | CompactFS, 1.65x |

This is the critical durability qualification. CompactFS's ordinary local-recoverable write path is markedly faster, but at the stronger backend-drained boundary it is slower for 4 KiB and faster for 1 MiB in this run. The two engines still have distinct persistence implementations; these figures compare the requested acknowledgement paths, not a proof of identical power-loss guarantees.

### Current performance conclusion

- **Large writes:** CompactFS is faster in both the local-recoverable and backend-synced measurements.
- **Small writes:** CompactFS wins at local-recoverable sync; Couchbase wins when CompactFS backend drain is included.
- **Reads:** Couchbase Lite remains faster at both tested sizes.
- **Warm 256-entry listings:** CompactFS is now faster, with fewer allocations in this measured path.

The current evidence favours CompactFS for write-heavy workloads with substantial payloads and directory enumeration, while Couchbase retains advantages for reads and small writes at the stronger sync boundary. A workload-weighted mixed benchmark is now more useful than further isolated microbenchmarks. No production backend migration is made by this spike.


## 34. Paired path-resolution benchmarks (18 December 2026)

The paired path-stat benchmarks completed successfully in [storage benchmark run 50191351833](https://github.com/zharia/v-sftp/actions/runs/50191351833), commit `41a44271d6a147c12a38e7cbe6c44beb114a7820`. Both adapters were measured sequentially on the same AMD EPYC 9V74 runner with Go 1.25.0, one benchmark CPU and five samples per path depth. Each benchmark builds its namespace fixture outside the timed loop and measures repeated `Stat` calls at depths 1, 3 and 6.

### Path-stat results

Medians calculated from the five raw samples in artifact `paired-storage-comparison-41a44271d6a147c12a38e7cbe6c44beb114a7820`:

| Path depth | Couchbase Lite | CompactFS | CompactFS advantage |
| ---: | ---: | ---: | ---: |
| 1 | 15.053 µs | 0.779 µs | 19.3x |
| 3 | 16.045 µs | 1.210 µs | 13.3x |
| 6 | 17.358 µs | 1.952 µs | 8.9x |

Allocation results:

| Path depth | Couchbase Lite | CompactFS |
| ---: | ---: | ---: |
| 1 | 2,840 B/op, 34 allocs/op | 96 B/op, 4 allocs/op |
| 3 | 3,320 B/op, 44 allocs/op | 200 B/op, 5 allocs/op |
| 6 | 4,024 B/op, 59 allocs/op | 384 B/op, 6 allocs/op |

CompactFS's path-resolution advantage is substantial and persists as depth increases. Its latency rises with path depth, but remains below 2 µs at depth six in this fixture. Couchbase's path-stat latency and allocations also rise with depth, reaching 17.358 µs and 59 allocations at depth six.

This result rules out slow path resolution as the explanation for CompactFS's slower standalone read benchmark. The measured CompactFS `Stat` path is 8.9–19.3x faster, while the separate read benchmark still favours Couchbase Lite. The read difference must lie elsewhere in the read path (for example, data-file access, chunk lookup or cache behaviour); these measurements do not isolate which component is responsible.

**Decision:** do not add a CompactFS path-resolution cache. The native resolver is already substantially faster than Couchbase's measured path, and another cache would add invalidation complexity without evidence of a worthwhile gain. The next performance work should focus on the actual read path or a representative mixed workload, not further path-stat optimisation.

### Validation status

The corrected benchmark workflow passed all five jobs. Core CI, storage contract/recovery integration, SFTP protocol integration, FUSE, OpenSSH interoperability, container restart, Kubernetes build/schema validation and live Kubernetes deployment/backup/restore also passed for the benchmark code revision. The earlier malformed workflow revision failed before running jobs and is superseded by the corrected successful run.

Couchbase Lite remains the production backend. These microbenchmarks establish a path-resolution advantage for CompactFS, not an overall backend winner or a reason to migrate without workload-weighted and durability-qualified evidence.


## 35. CompactFS read-path configuration correction

The adapter previously passed `option.WithRead(core.ReadConfig{})` to CompactFS. This is an explicit opt-out: it disables the decoded immutable-chunk cache and sequential read-ahead. The upstream CompactFS default is a bounded 128 MiB decoded cache, four concurrent loads, four-chunk read-ahead, and raw refill. This made the earlier adapter read benchmark unrepresentative of the intended production configuration.

The explicit zero-value override has been removed. CompactFS now uses its documented defaults, preserving the bounded cache and read-ahead. The earlier Couchbase-versus-CompactFS read numbers must not be treated as evidence of an inherent CompactFS read-path disadvantage; they were measured with CompactFS's read cache disabled. No additional diagnostic benchmark is being introduced. The existing storage benchmark and integration suite are sufficient to validate this configuration change.


## 36. Concurrent reads on shared CompactFS readers

The adapter's CompactFS reader previously held an exclusive mutex across every `ReadAt`. That serialized independent read requests sharing one open reader, despite CompactFS core's `DataFile.ReadAt` being designed for concurrent reads and its underlying `File.ReadAt` using a read lock. The adapter now uses an `sync.RWMutex`: concurrent `ReadAt` calls share the read lock, while `Close` takes the exclusive lock and remains a barrier against in-flight reads. This removes adapter-level read serialization without weakening close semantics. The existing integration, race, SFTP protocol and end-to-end workflows validate the change.
