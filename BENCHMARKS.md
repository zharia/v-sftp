# Storage benchmarks

The current SFTP and Linux FUSE filesystem data plane is CompactFS. Couchbase Lite is retained for account/authentication records only. The Couchbase Lite filesystem benchmark sections below are historical evidence from before the CompactFS migration; they are not measurements of the current runtime.

## Current CompactFS end-to-end SFTP comparison

- Workflow: [CompactFS/OpenSSH throughput run #7](https://github.com/zharia/v-sftp/actions/runs/50200502731)
- Commit: `0e731414a9e5b7a4f7e98cff5477c0b7e3aa8469`
- Runner: Ubuntu 24.04, Intel Xeon 6975P-C, 4 vCPU
- Runtime: Go 1.25.0
- Method: real SSH/SFTP over loopback TCP, same Go client and transfer sequence, three samples per configuration, one and two CPU settings.
- Backend: CompactFS account volume with 64 MiB raw writeback cache; OpenSSH internal-sftp is the comparison baseline.

Median throughput in MB/s:

| Transfer | Size | CPUs | V-SFTP / CompactFS | OpenSSH | Relative |
|---|---:|---:|---:|---:|---:|
| Upload | 4 KiB | 1 | 12.64 | 20.89 | -39.5% |
| Upload | 4 KiB | 2 | 12.03 | 20.10 | -40.1% |
| Upload | 64 KiB | 1 | 138.58 | 223.94 | -38.1% |
| Upload | 64 KiB | 2 | 128.53 | 164.83 | -22.0% |
| Upload | 1 MiB | 1 | 331.00 | 336.45 | -1.6% |
| Upload | 1 MiB | 2 | 299.10 | 259.64 | +15.2% |
| Upload | 16 MiB | 1 | 368.74 | 344.02 | +7.2% |
| Upload | 16 MiB | 2 | 331.23 | 278.48 | +18.9% |
| Download | 4 KiB | 1 | 11.29 | 14.02 | -19.5% |
| Download | 4 KiB | 2 | 10.58 | 16.32 | -35.2% |
| Download | 64 KiB | 1 | 134.42 | 202.11 | -33.5% |
| Download | 64 KiB | 2 | 126.31 | 163.27 | -22.6% |
| Download | 1 MiB | 1 | 460.51 | 569.12 | -19.1% |
| Download | 1 MiB | 2 | 481.89 | 602.72 | -20.0% |
| Download | 16 MiB | 1 | 848.54 | 917.47 | -7.5% |
| Download | 16 MiB | 2 | 968.51 | 1,172.00 | -17.4% |

Large uploads are competitive and exceed OpenSSH in several configurations. Small uploads remain slower, while the download gap narrows at 16 MiB. This is a loopback comparison, not a WAN or production-storage SLO. The CompactFS result is the relevant end-to-end evidence for the current SFTP backend.

## Historical Couchbase Lite Go benchmarks (pre-CompactFS adoption)

Source: `storage_benchmark_test.go`.

The suite currently measures:

- Couchbase Lite staged write and atomic publication for 4 KiB and 1 MiB files.
- Full-file reads using a persistent reader.
- 16 KiB range reads from a 1 MiB file.
- Namespace operations: create/write, stat, rename and remove.

Run locally in an environment with the pinned Couchbase Lite C native library and CGo enabled:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5
```

The dedicated GitHub Actions workflow runs shorter repeated samples as regression signals. Record the commit, runner, Couchbase Lite version, benchmark parameters and complete output when comparing results. CI timings are not production throughput guarantees.

## CompactFS multi-account resource envelope

- Workflow: [Storage backend benchmarks #50341766531](https://github.com/zharia/v-sftp/actions/runs/50341766531)
- Commit: `0e8396674faec6cfd834fab4713bda03e8ca9cc9`
- Runner: GitHub-hosted Ubuntu 24.04.5, Linux amd64
- Workload: open 32 account-scoped volumes (the configured default cap), write and publish one 60 KiB file per account, and drain each volume's immutable backend.
- Raw-cache configuration: 4 MiB per account × 32 = 128 MiB configured.

| Metric | Measured |
|---|---:|
| Resident memory increase | 15.1 MiB |
| Open descriptor increase | 8,256 (8,265 total) |
| Metadata database handles | 32 |
| Raw-writeback directory handles | 8,224 |
| Goroutine increase | 352 (354 total) |
| Metadata footprint | 1,048,576 bytes |
| Immutable-object footprint | 1,966,080 bytes |
| Raw-writeback footprint | 1,969,344 bytes |

Raw results are retained in [capacity-envelope artifact 17247725477](https://github.com/zharia/v-sftp/actions/runs/50341766531/artifacts/17247725477). The recorded runner environment was Ubuntu 24.04.5 LTS, Linux kernel `7.0.0-1020-azure`, x86_64/Linux amd64, `/dev/nvme0n1p1` formatted ext4, Go 1.27.5 and glibc 2.39-0ubuntu8.12. The CompactFS-only capacity job does not load Couchbase Lite; account-database/runtime integration separately pins Couchbase Lite C 4.1.3-2. Disposable-kind PVC acceptance uses its test cluster's default provisioner and is not evidence for a production CSI/storage class. These are the validated CI environments, not a claim that all Linux kernels or filesystems are supported.

The result exposed the need to budget file descriptors explicitly: the daemon now validates its soft `RLIMIT_NOFILE` against the configured volume count, SSH connection slots and service reserve before opening listeners. The default 32-volume configuration requires 9,024 descriptors; the Debian systemd unit sets `LimitNOFILE=65536`. Container/orchestrator deployments must supply an equivalent nofile limit. These are runner observations, not a production hardware capacity guarantee.

## Interpretation

- Write benchmarks include chunk creation, staged persistence and atomic publication.
- Read benchmarks use a stable open reader; they do not include reader-open cost on every iteration.
- Range-read benchmarks measure bounded reads from the middle of a file.
- Namespace benchmarks include the document transactions required for each operation.
- Allocation counts matter alongside elapsed time: sparse files should consume metadata proportional to populated chunks, not logical file size.
- The benchmark suite is not an end-to-end SFTP benchmark; it excludes SSH encryption, packet framing, network latency and client behaviour.

## Paired SFTP/OpenSSH comparison

The historical paired workflow ran the same Go SFTP client, payloads and operation sequence against v-sftp/Couchbase Lite and OpenSSH/internal-sftp on the same Ubuntu runner over loopback TCP. It predates the CompactFS SFTP data-plane adoption and must not be used as current CompactFS performance evidence. It captures the environment, process resource usage, server commit-batch statistics, allocation profiles and CPU profiles. The primary comparison retains v-sftp's default Couchbase Lite Full Sync durability.

### Latest run after writer-open preflight removal

- Workflow: [SFTP performance benchmark batch #50028102782](https://github.com/zharia/v-sftp/actions/runs/50028102782)
- Benchmark commit: `997bab821ce02a93e4450c445d3c699a2a3f8875`
- Runner: Ubuntu 24.04, AMD EPYC 7763, 4 vCPU, 15 GiB RAM
- Runtime: Go 1.25.0; Couchbase Lite C 4.1.3
- Parameters: 300 ms per sample, three repetitions, CPU settings 1 and 2
- Raw evidence: artifact `sftp-benchmarks-997bab821ce02a93e4450c445d3c699a2a3f8875` (artifact ID 17104575638; 90-day retention)

Median throughput in MB/s; values are CPU=1 / CPU=2. The concurrent-upload benchmark uses eight / sixteen parallel clients.

| Workload | v-sftp MB/s | OpenSSH MB/s |
|---|---:|---:|
| Upload 4 KiB | 3.25 / 3.28 | 7.92 / 7.47 |
| Upload 64 KiB | 42.90 / 41.92 | 84.08 / 80.03 |
| Upload 1 MiB | 114.89 / 112.28 | 153.79 / 145.19 |
| Upload 16 MiB | 130.55 / 125.72 | 168.27 / 159.95 |
| Download 4 KiB | 5.58 / 5.20 | 7.34 / 6.89 |
| Download 64 KiB | 71.11 / 66.95 | 108.02 / 88.66 |
| Download 1 MiB | 246.58 / 234.71 | 307.05 / 272.61 |
| Download 16 MiB | 396.75 / 389.18 | 442.46 / 430.19 |

Median operation latency in milliseconds (CPU=1 / CPU=2):

| Operation | v-sftp | OpenSSH | Relative latency |
|---|---:|---:|---:|
| Metadata lifecycle | 3.077 / 3.185 | 0.762 / 0.801 | 4.04× / 3.98× |
| Random-offset overwrite | 2.111 / 2.133 | 0.338 / 0.369 | 6.24× / 5.77× |
| Append | 1.330 / 1.355 | 0.338 / 0.365 | 3.93× / 3.71× |

Concurrent upload throughput was 55.38 / 119.14 MB/s for v-sftp versus 214.75 / 180.51 MB/s for OpenSSH with eight / sixteen clients respectively (3.88× / 1.52× operation-latency ratio).

The writer-open change materially narrowed the small-file gap in this paired run: 4 KiB upload is now 2.3–2.4× slower than OpenSSH, and 64 KiB upload 1.9–2.0× slower. The earlier pre-optimisation run showed a much larger 4 KiB gap, but it ran on a different EPYC model (9V74 versus 7763); cross-run deltas are directional, not a controlled A/B result.

The Full Sync isolation run measured 4 KiB upload at 1.262 / 1.250 ms with Full Sync and 0.879 / 0.932 ms without it. For 64 KiB, the corresponding medians were 1.528 / 1.563 ms and 1.194 / 1.211 ms. Full Sync therefore contributes roughly 0.3–0.4 ms to these small writes, but does not explain the entire gap. Full Sync remains enabled in the supported configuration.

For selected operations, disabling Full Sync reduced metadata latency from 3.077 / 3.185 ms to 2.184 / 2.189 ms, random-offset latency from 2.111 / 2.133 ms to 1.768 / 1.797 ms, and append latency from 1.330 / 1.355 ms to 0.972 / 1.006 ms. Concurrent-upload latency changed only slightly. These diagnostic values are not production-mode results.

The Couchbase Lite storage microbench measured a 4 KiB staged write at about 0.76 ms, a 1 MiB staged write at about 2.84 ms, and the create/write/stat/rename/remove namespace sequence at about 1.99–2.08 ms. This isolates a substantial part of the remaining cost in the storage namespace path itself; the cached-reader microbenchmarks should not be interpreted as cold-disk throughput.

### Latest profiling findings

- Metadata CPU capture: `runtime.cgocall` accounted for 60% of a short 50 ms sample; treat this as directional because the sample is small.
- Concurrent-upload CPU capture: `runtime.cgocall` 49.3%, `Syscall6` 24.0%, with SSH packet decoding also visible.
- Upload CPU capture: `runtime.cgocall` 24.5%, `Syscall6` 18.9%, and futex activity 11.3%.
- Concurrent-upload allocation capture: SSH `readPacket` 71.6%, SFTP allocator pages 10.4%, chunk-buffer pool 3.7%. The SSH transport/client allocation profile dominates this capture, not the storage adapter alone.

### Next optimisation targets

1. Reduce Couchbase Lite namespace overhead: profile and reduce repeated `GetEntryID`, `GetJSON`, `PutJSON`, `Delete`, and transaction begin/end calls in create/stat/rename/remove.
2. Evaluate a combined native lookup or typed Fleece access only where it measurably reduces CGo crossings or copies; preserve transaction and cache invalidation correctness.
3. Keep Full Sync enabled. The diagnostic demonstrates that disabling it does not close the remaining gap.
4. Re-run the same paired benchmark after each material change; do not infer gains from different runner generations.

### Previous baseline before writer-open optimisation

- Workflow: [SFTP performance benchmark batch #50023866321](https://github.com/zharia/v-sftp/actions/runs/50023866321)
- Benchmark commit: `4c1daaf887c3b12e2bf0fe1932b04f551d7a6c83`
- Runner: Ubuntu 24.04, AMD EPYC 9V74, 4 vCPU, 15 GiB RAM
- Runtime: Go 1.25.0; Couchbase Lite C 4.1.3
- Parameters: 300 ms per sample, three repetitions, CPU settings 1 and 2
- Raw evidence: workflow artifact `sftp-benchmarks-4c1daaf887c3b12e2bf0fe1932b04f551d7a6c83` (90-day retention)

The table reports median throughput in MB/s across the three samples. Values are CPU=1 / CPU=2; the concurrent-upload benchmark uses eight / sixteen parallel clients respectively.

| Workload | v-sftp MB/s | OpenSSH MB/s | Assessment |
|---|---:|---:|---|
| Upload 4 KiB | 0.70 / 0.43 | 6.17 / 6.65 | Small-file publication remains substantially slower |
| Upload 64 KiB | 23.69 / 23.33 | 99.04 / 88.37 | Material gap |
| Upload 1 MiB | 108.51 / 68.56 | 135.19 / 157.28 | Variable; CPU=2 samples show high variance |
| Upload 16 MiB | 151.96 / 160.37 | 150.91 / 155.65 | Near parity |
| Download 4 KiB | 8.12 / 7.54 | 11.16 / 10.03 | 27–33% lower throughput |
| Download 64 KiB | 100.75 / 95.07 | 158.00 / 133.46 | 36–40% lower throughput |
| Download 1 MiB | 348.06 / 340.61 | 426.53 / 400.06 | 14–18% lower throughput |
| Download 16 MiB | 564.36 / 591.79 | 629.44 / 682.91 | 10–13% lower throughput |

Metadata and small mutation operations are still the dominant deficit. Median operation latency (milliseconds; CPU=1 / CPU=2):

| Operation | v-sftp | OpenSSH | Relative latency |
|---|---:|---:|---:|
| Metadata lifecycle (create/write/close/stat/rename/remove) | 2.68 / 5.12 | 0.50 / 0.54 | 5.3× / 9.5× |
| Random-offset overwrite | 2.02 / 1.89 | 0.22 / 0.25 | 9.1× / 7.7× |
| Append | 1.18 / 1.23 | 0.21 / 0.24 | 5.5× / 5.1× |

Concurrent upload throughput was 61.10 / 146.23 MB/s for v-sftp versus 329.45 / 272.12 MB/s for OpenSSH with eight / sixteen clients respectively. The 16 MiB upload result is strong: the database-backed implementation is at parity with OpenSSH on this runner. It does not generalise to small files: a 4 KiB upload takes roughly 9–16 times as long, and metadata, random-write and append operations remain several times slower. The CPU=2 1 MiB upload result is noisy and must not be treated as a stable regression estimate.

### Profiling findings

- The concurrent-upload server CPU profile attributes 62.9% of sampled CPU to `runtime.cgocall`; `BlobWriter.Write` accounts for 24.2% cumulative CPU and SFTP `openWriter` for 22.6%.
- The metadata profile also shows substantial native-call overhead (42.9% `runtime.cgocall`) and a smaller `reflect.maplen` signal, consistent with repeated CBL operations and JSON/map handling on namespace paths.
- Concurrent-upload allocation profiles are dominated by SSH packet decoding (66.4%), SFTP allocator pages (10.0%) and chunk-buffer pool allocations (9.2%). Storage adapter allocations are not the sole allocation driver.
- Profiles are short, fixed-iteration diagnostic captures; treat percentages as directional, not as production-wide CPU attribution.

A separate diagnostic run disabled Full Sync for selected metadata, random-write, append and concurrent-upload cases. It reduced some operation costs inconsistently (for example, append by about 32% on CPU=1), but did not remove the multi-fold gap to OpenSSH. The primary benchmark retained Full Sync, and the default durability policy is unchanged. Do not use the no-Full-Sync diagnostic as a supported performance result.

### Next optimisation targets

1. Reduce CGo crossings and repeated document fetches on the SFTP open/write/metadata path; profile `openWriter`, `Stat`, `Rename`, `GetChildID` and `GetEntryID`.
2. Replace repeated generic JSON/map round-trips with combined native operations or typed Fleece access where it materially reduces calls and copies.
3. Extend the durability diagnostic to include 4 KiB and 64 KiB sequential uploads, so per-file publication cost can be separated from data-transfer cost.
4. Re-run the exact paired workflow after each material optimisation. Do not weaken Full Sync or claim a throughput improvement without fresh paired evidence.

## lwext4 RAM block-device experiment

The optional `bench/lwext4-ramfs` harness measures upstream lwext4 operating on a RAM-backed block device. It is a C filesystem-engine experiment, not a v-sftp backend or a directly comparable Couchbase Lite benchmark. Keep its results separate from Go storage measurements.

## Benchmark policy

- Do not publish historical SQLite filesystem results as current v-sftp performance.
- Do not compare unlike operations or conflate storage API results with end-to-end SFTP throughput.
- Tune chunk size, staging behaviour and lock granularity only from reproducible measurements.
- Keep benchmarks separate from the fast correctness gate.


The next paired run is being triggered after removing the redundant SFTP `Stat` preflight from writer opens. The new Full Sync isolation step also measures 4 KiB and 64 KiB uploads with Full Sync disabled diagnostically, allowing per-file durability cost to be estimated without changing the supported runtime policy.


## 20. Current storage-adapter benchmark and acceptance results

The latest paired benchmark completed on 2026-12-17 in [SFTP performance benchmark batch #50032500831](https://github.com/zharia/v-sftp/actions/runs/50032500831), commit `6dff6a998ddd3376f31ba73b71986a06f306af0f` on `workstream/storage-adapter`.

- Runner: GitHub-hosted Ubuntu 24.04, Intel Xeon 6975P-C virtual machine, 4 vCPU, 15 GiB RAM.
- Runtime: Go 1.25.0; Couchbase Lite C 4.1.3.
- Method: paired v-sftp/Couchbase Lite and OpenSSH/internal-sftp runs on the same runner over loopback TCP; three benchmark samples at CPU settings 1 and 2. The concurrency case uses eight and sixteen clients respectively.
- Raw evidence: [artifact `sftp-benchmarks-6dff6a998ddd3376f31ba73b71986a06f306af0f`](https://github.com/zharia/v-sftp/actions/runs/50032500831) (artifact ID 17104619268; expires 2027-03-17).

### 20.1 Paired transfer throughput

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

Large sequential downloads are now comparatively close to OpenSSH on this runner (approximately 7% lower at CPU=1 for 16 MiB; CPU=2 favours OpenSSH by approximately 15%). Upload throughput remains behind OpenSSH at every measured payload size, with the largest relative deficit on small files. This is an observed result for this runner and harness, not a production capacity guarantee.

### 20.2 Metadata, mutation and concurrency

Median operation latency in milliseconds; CPU=1 / CPU=2. Concurrent upload throughput is MB/s.

| Workload | v-sftp | OpenSSH |
|---|---:|---:|
| Metadata lifecycle | 1.688 / 1.768 | 0.338 / 0.328 |
| Random-offset overwrite | 1.245 / 1.287 | 0.171 / 0.169 |
| Append | 0.758 / 0.798 | 0.181 / 0.164 |
| Concurrent upload, 8 / 16 clients | 72.05 / 211.44 | 556.87 / 455.20 |

Metadata lifecycle remains about 5.0–5.4 times slower than OpenSSH. Random-offset overwrite is about 7.3–7.6 times slower, and append about 4.2–4.9 times slower. Concurrent-upload results are materially variable across CPU settings and sample runs; retain the raw samples when evaluating changes rather than treating one median as a stable capacity figure.

### 20.3 Full Sync isolation

The primary paired benchmark retains the supported Full Sync durability policy. A separate disposable-database diagnostic measured selected workloads with Full Sync disabled:

| Workload | Full Sync enabled (CPU=1 / CPU=2) | Full Sync disabled (CPU=1 / CPU=2) |
|---|---:|---:|
| Upload 4 KiB (MB/s) | 5.74 / 5.54 | 6.66 / 7.52 |
| Upload 64 KiB (MB/s) | 70.96 / 68.39 | 91.25 / 86.44 |
| Metadata lifecycle (ms) | 1.688 / 1.768 | 1.278 / 1.317 |
| Random-offset overwrite (ms) | 1.245 / 1.287 | 1.062 / 1.092 |
| Append (ms) | 0.758 / 0.798 | 0.572 / 0.600 |
| Concurrent upload (MB/s) | 72.05 / 211.44 | 74.71 / 223.10 |

Full Sync has a measurable effect on small durable operations, but disabling it barely changes concurrent-upload throughput. The diagnostic does not establish an equivalent crash/power-loss durability contract. Full Sync remains enabled in supported runtime configuration; these no-Full-Sync figures are diagnostic only.

### 20.4 Combined native entry lookup microbenchmark

The Couchbase Lite microbenchmark isolates the newly combined entry/node lookup from the rest of the SFTP stack:

| Implementation | Median latency | Allocations |
|---|---:|---:|
| Two CGo calls | approximately 6.03 µs | 2,144 B/op; 8 allocs/op |
| Combined CGo call | approximately 5.73 µs | 1,120 B/op; 6 allocs/op |

This is approximately a 5% latency reduction and a 48% reduction in measured allocation bytes for this isolated lookup. It is not evidence of a 5% end-to-end SFTP improvement: the operation is a small component of a larger path, and the benchmark does not isolate a full production workload A/B.

### 20.5 Current profiles and interpretation

The short concurrent server CPU profile attributed 53.2% of sampled CPU to `runtime.cgocall` and 12.8% to `Syscall6`. The concurrent server allocation profile attributed 68.5% of sampled allocation space to SSH transport packet reads, 9.7% to the SFTP allocator and 7.0% to the storage chunk-buffer pool. These are short diagnostic captures (approximately 0.5 seconds for the CPU profile), not stable production-wide attribution.

The evidence suggests two distinct optimisation domains:

1. **Native storage boundary:** CGo crossings and Couchbase Lite document/blob operations remain visible in CPU profiles. The combined lookup reduces allocations in its isolated benchmark, but further consolidation must be justified by end-to-end paired results and must preserve transaction, revision and cache-invalidation semantics.
2. **SSH/SFTP transport:** the SSH transport packet reader dominates the captured concurrent allocation profile. Storage-only allocation changes cannot eliminate this transport cost. Any transport optimisation must retain protocol interoperability and security properties.

The benchmark also confirms that the Full Sync durability cost is not the principal explanation for the concurrent-upload gap. Do not weaken the durability policy to improve a benchmark number.

### 20.6 Acceptance matrix for the benchmark commit

All nine current push-triggered workflows completed successfully on commit `6dff6a998ddd3376f31ba73b71986a06f306af0f`:

- [Core CI #50032500890](https://github.com/zharia/v-sftp/actions/runs/50032500890): Couchbase Lite filesystem/account/import unit tests, storage race check, vet, package compilation and benchmark-harness compilation.
- [Integration tests #50032500868](https://github.com/zharia/v-sftp/actions/runs/50032500868): Couchbase Lite storage contract/recovery and SFTP protocol/disconnect integration.
- [End-to-end acceptance #50032500860](https://github.com/zharia/v-sftp/actions/runs/50032500860): real OpenSSH SFTP client interoperability.
- [Container deployment acceptance #50032500852](https://github.com/zharia/v-sftp/actions/runs/50032500852): hardened non-root container and persistent-state restart.
- [Kubernetes deployment validation #50032500797](https://github.com/zharia/v-sftp/actions/runs/50032500797): rendered manifest schema validation and OCI image build.
- [Kubernetes live deployment and backup/restore acceptance #50032501052](https://github.com/zharia/v-sftp/actions/runs/50032501052): disposable cluster deployment, SFTP exercise, cold backup and PVC restore.
- [Kernel-mounted FUSE acceptance #50032501054](https://github.com/zharia/v-sftp/actions/runs/50032501054): actual kernel-mounted filesystem operations.
- [SFTP performance benchmark batch #50032500831](https://github.com/zharia/v-sftp/actions/runs/50032500831): paired OpenSSH comparison, Full Sync diagnostics, storage microbenchmarks and CPU/allocation profiles.
- [Package validation #50032500829](https://github.com/zharia/v-sftp/actions/runs/50032500829): packaging scripts, manual pages, release snapshot and clean Debian Bookworm package installation.

This is repository-hosted CI evidence. It does not replace production-host acceptance, production storage/CSI restore testing, capacity testing or a sustained soak test.


### 20.7 Directory-listing native-fetch A/B (2026-12-17)

The benchmark batch on commit `e1412ccd723d8f87d91402ef3457020ab3cb45d2` completed successfully. It compares the native C-side indexed-entry query plus per-child `CBLCollection_GetDocument` retrieval against the previous Go per-child `GetJSON` path. Both variants use the same 256-entry Couchbase Lite namespace, perform the same filesystem-level metadata construction, and were measured for five samples at CPU settings 1 and 2.

| Variant | Median latency (CPU 1 / CPU 2) | Bytes/op | Allocations/op |
|---|---:|---:|---:|
| Native C document retrieval | 3.83 / 3.77 ms | 609.1 KB | 5,173–5,174 |
| Previous Go per-child fetch | 3.64 / 3.52 ms | 736.0 KB | 5,939–5,940 |

The native path reduces allocated bytes by approximately 17.3% and allocation count by 12.9%, but is approximately 5.3–7.1% slower by median. It therefore does **not** pass the latency objective. The reduction in allocations is not sufficient to justify making this the preferred implementation without a subsequent optimisation that reverses the latency regression.

The end-to-end SFTP directory-list benchmark on the same runner reports:

| Implementation | Median latency (CPU 1 / CPU 2) | Bytes/op | Allocations/op |
|---|---:|---:|---:|
| v-sftp | 4.81 / 4.82 ms | 120.6 KB | 1,086 |
| OpenSSH internal-sftp | 0.89 / 0.93 ms | 129.3 KB | 1,092 |

The SFTP comparison is a loopback, hosted-runner diagnostic, not a production capacity claim. It does show that the remaining latency is not explained by Go allocation count alone: v-sftp allocates slightly fewer bytes and fewer objects in this test, yet takes roughly 5.2× as long.

**Follow-up implementation under measurement:** commit `7c960e9507cadd3c39d2907134a5cde28a243ec5` replaces full-document JSON serialisation with a native metadata-only projection. It emits only the fields consumed by `storage.Metadata`, leaving chunk maps, blob extents, children and writer state out of the listing payload. A regression test compares every listed metadata field against `Stat` for both a file and a directory. The paired benchmark for this projection completed successfully in [workflow #50042181334](https://github.com/zharia/v-sftp/actions/runs/50042181334). Results are recorded in section 20.8 below. The metadata-only projection passed the latency objective and is retained; the earlier full-document native-fetch variant remains rejected.

The benchmark artifact is [sftp-benchmarks-e1412ccd723d8f87d91402ef3457020ab3cb45d2](https://github.com/zharia/v-sftp/actions/runs/50040175904). The benchmark job and artifact upload both completed successfully.


### 20.8 Metadata-only native projection A/B and profiling (2026-12-17)

The paired benchmark completed on commit `d7e662031bd74d13cefaecc8db6ebfef588417d9` in [workflow #50042181334](https://github.com/zharia/v-sftp/actions/runs/50042181334). The runner was Ubuntu 24.04, AMD EPYC 9V74 (4 vCPU, 15 GiB RAM), Go 1.25.0 and Couchbase Lite C 4.1.3. Five samples were captured at CPU settings 1 and 2 for the same 256-entry directory.

| Variant | Median latency (CPU 1 / CPU 2) | Bytes/op | Allocations/op |
|---|---:|---:|---:|
| Native metadata-only projection | 4.054 / 3.958 ms | 461.6 KB | 3,892 |
| Go per-child document fetch | 4.258 / 4.111 ms | 736.0 KB | 5,939–5,940 |

The projection improves median latency by approximately 4.8% at CPU 1 and 3.7% at CPU 2. It reduces allocated bytes by approximately 37.3% and allocation count by approximately 34.5%. Unlike the earlier native full-document retrieval attempt, this candidate improves both latency and allocation pressure and is retained. The metadata regression test verifies that each listed file/directory metadata record matches `Stat`.

The SFTP-level directory-list workload remains materially behind OpenSSH in this run:

| Implementation | Median latency (CPU 1 / CPU 2) | Bytes/op | Allocations/op |
|---|---:|---:|---:|
| v-sftp | 5.080 / 5.143 ms | 120.6 KB | 1,086 |
| OpenSSH internal-sftp | 1.591 / 1.665 ms | 129.3 KB | 1,092 |

That is approximately 3.2× the OpenSSH latency, despite slightly fewer allocations. This points to remaining per-entry storage/native calls, metadata conversion and SFTP response construction/dispatch as the next directory-list investigation; the storage microbenchmark gain does not close the protocol-level gap.

The concurrent server allocation profile attributes approximately 68.5% of captured allocation space to SSH transport packet reads, 9.9% to the SFTP allocator and 7.9% to the Couchbase chunk-buffer pool. The upload server allocation profile attributes 67.9% to SSH packet reads, 18.1% to the chunk-buffer pool and 9.1% to dirty-chunk flush batching. These short profile captures are diagnostic, not production-wide attribution. They make SSH packet processing and chunk-buffer lifecycle the highest-value next profiling targets. Full Sync remains enabled in supported operation; no-Full-Sync runs are diagnostic only.

All jobs in the benchmark batch completed successfully. Core CI, storage contract/recovery and SFTP protocol/disconnect integration also passed on the subsequent documentation head (workflows #50042517431 and #50042517307). The benchmark artifact is `sftp-benchmarks-d7e662031bd74d13cefaecc8db6ebfef588417d9` (artifact ID 17110636564).


### 20.9 Rejected 16 MiB staging-pool experiment (2026-12-17)

[Benchmark workflow #50044189625](https://github.com/zharia/v-sftp/actions/runs/50044189625) completed successfully on commit `2a7e2b5cb72691934570dbdd1f655309b2bd6e7a`. Core CI #50044167697 and the protocol, storage-recovery and OpenSSH interoperability workflows also passed for the experiment's code head.

The experiment is reverted pending a paired A/B result; the 16 MiB pool tier was removed in commit `736618d30635da39a2cedbbe1a42c8bf1ec82a58`. Code inspection confirms that a 16 MiB-capacity pool buffer does allow `flushDirtyChunksBatch` to accumulate and issue a larger `BlobWriter.Write`; the 4 MiB value only bounds the fallback allocation when the pooled buffer is undersized. The candidate therefore could reduce native write calls, but it also introduces 16 MiB staging allocations. The allocation profile attributed 49,152 KiB (37.34% of captured allocation space) to the new XL pool constructor. The 16 MiB upload benchmark showed substantial run-to-run variance (53.13–144.71 MB/s), and the workflow did not include a matched 4 MiB baseline. These data do not establish either a throughput win or a regression. Reverting the unproven candidate is a measurement-discipline decision, not a finding that larger writes are ineffective.

The 16 MiB upload benchmark did report 138.23, 53.13 and 144.71 MB/s at CPU 1, and 138.80, 139.25 and 138.05 MB/s at CPU 2. These are observations from a single run, not evidence of improvement. The profile also attributed 46.73% of allocation space to SSH `transport.readPacket`; chunk-buffer pool allocations remain material. Future work should first correct the measurement design: compare baseline and candidate in the same workflow on identical workloads, and only enlarge staging capacity if the write loop is also changed to consume that capacity. Full Sync remains enabled in supported operation.

Artifact: `sftp-benchmarks-2a7e2b5cb72691934570dbdd1f655309b2bd6e7a` (ID 17109874504).


## 21. Historical evaluation scope: Couchbase Lite versus filesystem-backed SFTP (2026-12-17)

This section records the pre-CompactFS-adoption evaluation. It compared the then-Couchbase-Lite-backed v-sftp filesystem with OpenSSH `internal-sftp` on a local filesystem. It is historical evidence, not the current backend decision or current runtime performance profile. CompactFS is now the SFTP/FUSE filesystem engine; Couchbase Lite is account/authentication storage only. The CompactFS end-to-end comparison in Section 26 is the current filesystem benchmark reference.

The paired benchmark must execute the same SFTP client, payloads, operation sequence, concurrency levels and loopback transport against both servers on the same runner. Keep the primary Couchbase Lite configuration on Full Sync. Report throughput, operation latency, CPU, allocations, memory/resource use and correctness/interop separately; do not collapse them into a single score. A diagnostic run with Full Sync disabled may explain durability overhead, but is not a supported result and must never replace the Full Sync comparison.

The latest paired run, [workflow #50050610965](https://github.com/zharia/v-sftp/actions/runs/50050610965), is still in progress on commit `e63f6dd8d713e29674c7b84b3a9fa368374c62d5`. No results from that run are recorded here until its benchmark output and artifact are available and inspected.

The latest completed correctness/acceptance matrix is on commit `7256048ad7708f82a3934555a777d6619abaffd0`:

- [Core CI #50050594818](https://github.com/zharia/v-sftp/actions/runs/50050594818): passed.
- [Storage contract/recovery and SFTP protocol/disconnect #50050594876](https://github.com/zharia/v-sftp/actions/runs/50050594876): both jobs passed.
- [OpenSSH end-to-end interoperability #50050594776](https://github.com/zharia/v-sftp/actions/runs/50050594776): passed.
- [Container acceptance #50050594875](https://github.com/zharia/v-sftp/actions/runs/50050594875): passed.
- [Kubernetes deployment validation #50050594773](https://github.com/zharia/v-sftp/actions/runs/50050594773): passed.
- [Live Kubernetes deployment and cold backup/restore #50050594839](https://github.com/zharia/v-sftp/actions/runs/50050594839): passed.
- [Kernel-mounted FUSE acceptance #50050594941](https://github.com/zharia/v-sftp/actions/runs/50050594941): passed.
- [Package validation #50050595012](https://github.com/zharia/v-sftp/actions/runs/50050595012): passed.

The benchmark remains the outstanding evidence for the current sparse-index and writer-registry changes. Until it completes, the previous paired results remain the latest measured performance baseline. No branch was created; work remains on `workstream/storage-adapter`, and `main` is untouched.


## 22. Couchbase Lite versus filesystem-backed SFTP paired benchmark (2026-12-17)

The paired benchmark completed successfully in [workflow #50050610965](https://github.com/zharia/v-sftp/actions/runs/50050610965), on benchmark commit `e63f6dd8d713e29674c7b84b3a9fa368374c62d5`. It compared v-sftp/Couchbase Lite with OpenSSH `internal-sftp` backed by a local filesystem on the same Ubuntu 24.04 / AMD EPYC 7763 (4 vCPU) runner, using Go 1.25.0 and Couchbase Lite C 4.1.3. Both endpoints used the same SFTP client, loopback transport, payloads and operation sequence; three samples were taken at CPU settings 1 and 2. Raw evidence and profiles are retained in artifact [`sftp-benchmarks-e63f6dd8d713e29674c7b84b3a9fa368374c62d5`](https://github.com/zharia/v-sftp/actions/runs/50050610965), artifact ID 17117836930.

This was the pre-CompactFS decision comparison: Couchbase Lite-backed SFTP versus filesystem-backed SFTP. It is retained for historical analysis only. The primary Couchbase Lite results retain Full Sync.

### 22.1 Transfer throughput

Median throughput in MB/s; CPU=1 / CPU=2:

| Workload | Couchbase Lite | OpenSSH filesystem |
|---|---:|---:|
| Upload 4 KiB | 3.20 / 3.18 | 7.99 / 7.52 |
| Upload 64 KiB | 42.59 / 40.47 | 86.93 / 82.17 |
| Upload 1 MiB | 116.73 / 113.66 | 153.55 / 147.95 |
| Upload 16 MiB | 130.53 / 125.57 | 171.79 / 160.58 |
| Download 4 KiB | 5.62 / 5.20 | 7.43 / 6.89 |
| Download 64 KiB | 72.33 / 66.89 | 107.85 / 88.36 |
| Download 1 MiB | 251.87 / 233.88 | 311.04 / 274.60 |
| Download 16 MiB | 407.71 / 387.31 | 439.21 / 438.95 |

Couchbase Lite is slower on every transfer size in this run. The gap is largest for small uploads (about 2.4× lower throughput at CPU=1) and 64 KiB downloads (about 1.5× lower). Large downloads are closest to parity, but still trail OpenSSH by about 7% at CPU=1 and 12% at CPU=2. These are short hosted-runner comparisons, not production throughput guarantees.

### 22.2 Metadata, mutation, listing and concurrency

Median operation latency in milliseconds; CPU=1 / CPU=2. Concurrent upload throughput is MB/s (eight / sixteen concurrent clients):

| Workload | Couchbase Lite | OpenSSH filesystem |
|---|---:|---:|
| Metadata lifecycle | 3.060 / 3.100 | 0.758 / 0.794 |
| Random-offset overwrite | 2.104 / 2.148 | 0.336 / 0.359 |
| Append | 1.312 / 1.368 | 0.334 / 0.356 |
| Directory listing | 6.735 / 6.915 | 2.024 / 2.098 |
| Concurrent upload throughput | 55.86 / 117.88 | 220.54 / 181.52 |

The largest deficits are namespace and mutation work: metadata lifecycle is about 4× slower, random-offset overwrite about 6×, append about 3.9× and directory listing about 3.3×. Concurrent upload throughput is also substantially lower and varies with CPU/client setting; preserve the raw samples rather than treating the two medians as a capacity curve.

### 22.3 Full Sync isolation

The supported benchmark retains Full Sync. A separate disposable-database diagnostic disabled Full Sync to estimate its contribution:

| Workload | Full Sync enabled | Full Sync disabled |
|---|---:|---:|
| 4 KiB upload (MB/s), CPU 1 / 2 | 3.20 / 3.18 | 4.63 / 4.42 |
| 64 KiB upload (MB/s), CPU 1 / 2 | 42.59 / 40.47 | 55.83 / 53.92 |
| Metadata lifecycle (ms), CPU 1 / 2 | 3.060 / 3.100 | 2.076 / 2.184 |
| Random-offset overwrite (ms), CPU 1 / 2 | 2.104 / 2.148 | 1.799 / 1.831 |
| Append (ms), CPU 1 / 2 | 1.312 / 1.368 | 0.969 / 1.002 |

Full Sync contributes materially to small sequential writes and metadata/mutation latency. However, the no-Full-Sync 4 KiB upload remains about 1.6–1.7× slower than OpenSSH; 64 KiB upload remains about 1.5–1.6× slower. Disabling Full Sync is not an acceptable production optimisation because it changes the durability contract. It is diagnostic only and remains disabled nowhere in supported runtime configuration.

### 22.4 Storage listing microbenchmark

On the same run, the 256-entry Couchbase Lite directory storage microbenchmark compared the native metadata projection against the Go per-child document fetch:

| Variant | Median latency (CPU 1 / CPU 2) | Bytes/op | Allocations/op |
|---|---:|---:|---:|
| Native metadata projection | 5.53 / 5.32 ms | 461.6 KB | 3,892 |
| Go per-child fetch | 5.86 / 5.69 ms | 736.0 KB | 5,939–5,940 |

The native projection remains a modest latency win (approximately 5–7%) and reduces allocation bytes by approximately 37% and allocation count by approximately 35%. It does not explain or close the approximately 3.3× end-to-end SFTP directory-listing gap.

### 22.5 Profiling and resource evidence

- Metadata CPU profile: `runtime.cgocall` was 57.1% of the short sample; `Syscall6` and futex each accounted for 14.3%. The sample contained only 70 ms of CPU samples and is directional.
- Concurrent server CPU profile: `runtime.cgocall` 57.7%, `Syscall6` 14.1%. CBL blob writes were visible at 20.5% cumulative CPU and SFTP writer-open at 14.1% cumulative CPU; cumulative stacks overlap and must not be added to flat percentages.
- Concurrent server allocation profile: SSH `transport.readPacket` 70.6%; SFTP allocator pages 10.7%; Couchbase chunk-buffer pool 4.5%. This identifies transport packet ownership/allocation as a major server allocation cost, distinct from the storage backend.
- 16 MiB upload server allocation profile: SSH packet reads 68.0%; chunk-buffer pool 18.1%; dirty-chunk flush batching 9.1%.
- The benchmark client process maximum RSS was 183,652 KiB for the v-sftp run and 175,932 KiB for OpenSSH. These are client-process `time -v` values, not isolated server RSS, so they must not be presented as server memory comparison.

The SSH transport packet allocation is not a safe scratch-buffer pooling target: the SSH transport copies decrypted packets to preserve lifetime across its cipher buffer reuse, and SFTP requests are processed asynchronously. Keep that ownership copy unless the upstream API provides an explicit lifetime-safe mechanism. The more direct backend-specific work is to reduce repeated Couchbase Lite native calls and query setup on namespace paths.

### 22.6 Follow-up priorities

1. Investigate directory listing first. `vs_cbl_list_children_with_nodes` currently constructs and compiles a SQL++ query for every listing, executes it, fetches every node document individually, builds JSON in C, then Go copies and unmarshals that JSON. Evaluate a parameterised prepared-query/cache design or typed native result path, with explicit query lifetime/thread-safety and database-close handling. Keep the existing path as the benchmark baseline and add correctness/race coverage.
2. Profile metadata lifecycle and random-offset overwrite at operation granularity. The native boundary is a dominant CPU signal; reduce round-trips only where the paired benchmark confirms end-to-end benefit.
3. Retain Full Sync. The diagnostic proves it is a contributor, not the whole performance gap.
4. Keep SSH packet-copy semantics intact; the current allocation profile does not justify unsafe buffer reuse.
5. Repeat the same paired benchmark after each material change on the same runner class. Do not claim success from a storage microbenchmark alone.

### 22.7 Evidence retention note

The sparse chunk-index lookup benchmark step completed successfully, but `sparse-chunk-lookup.txt` was absent from artifact 17117836930 because the artifact path list in the workflow revision used for that run did not yet include it. The workflow was subsequently corrected to retain this file. Do not claim a measured sparse-read improvement from this run; the sorted-index change remains algorithmically motivated pending retained benchmark output.

### 22.8 CI acceptance state

The paired benchmark job itself passed all steps and uploaded artifact 17117836930. On the subsequent documentation/workflow head `912f7262a87336b008d0a5428332cb3fa1bb6c7f`, integration (storage/recovery and SFTP protocol/disconnect), OpenSSH interoperability and container acceptance passed. At the time of this documentation update, core CI and the remaining FUSE, package, Kubernetes manifest and live backup/restore workflows were still queued or running; their final conclusions must be checked before calling the whole head green.


## 23. Prepared directory-query reuse candidate (2026-12-17)

Following the paired listing deficit in section 22, the native C adapter now retains one compiled Couchbase Lite query per database handle for each directory-listing shape (`ListChildren` and `ListChildrenWithNodes`). The query uses `$ACCOUNT` and `$PARENT` parameters, which are rebound before each execution, rather than compiling a query string with interpolated identifiers on every listing. Cached query objects are released before their owning database is closed. The engine serializes access to its shared native database handle, so parameter mutation and execution occur under the existing database ownership lock.

Regression coverage alternates account/parent parameter sets on the same native database handle and repeats a prior binding. It verifies both listing APIs return the correct entries and node metadata without leaking prior query parameters. Core unit tests, the Couchbase storage race check, vet, package compilation, benchmark-harness compilation, storage contract/recovery integration and SFTP protocol/disconnect integration passed on code commit `a9e70150840bbcd7295f5a1c73f3f110ff8d0c1c`. OpenSSH interoperability, FUSE, Kubernetes schema/image build and package validation also passed on that head; live Kubernetes backup/restore and container acceptance were still running at the time of this entry.

The follow-up paired benchmark is [workflow #50056595699](https://github.com/zharia/v-sftp/actions/runs/50056595699), triggered on commit `7fb384e146733776c30c0aa675ca5b546be071f5`. It includes the prepared-query candidate and retains the sparse chunk-index output in the artifact. The benchmark was still running when this entry was written; no performance claim is made until its paired OpenSSH run and artifact have been inspected. Couchbase's C API documentation explicitly recommends retaining a compiled query for repeated execution and using parameter bindings when only values change: [CBLQuery documentation](https://docs.couchbase.com/mobile/4.1.0/couchbase-lite-c/C/html/group__query.html).

## 24. Prepared-query paired benchmark and sparse-index evidence (2026-12-17)

The prepared directory-query reuse candidate was measured in [paired benchmark workflow #50056595699](https://github.com/zharia/v-sftp/actions/runs/50056595699), triggered on code commit `7fb384e146733776c30c0aa675ca5b546be071f5`. The run completed successfully and retained artifact 17116753723. It compares the same Go SFTP client and loopback workloads against OpenSSH `internal-sftp` on one Ubuntu 24.04 runner (AMD EPYC 9V45, 4 vCPU, Go 1.25.0, Couchbase Lite C 4.1.3). Three samples were collected at CPU settings 1 and 2. Values below are pooled medians across the six samples; this is a concise summary, not a cross-run comparison.

### 24.1 End-to-end SFTP comparison

| Workload | Couchbase Lite | OpenSSH + filesystem |
|---|---:|---:|
| Upload 4 KiB | 4.53 MB/s | 10.05 MB/s |
| Upload 64 KiB | 61.77 MB/s | 112.78 MB/s |
| Upload 1 MiB | 195.72 MB/s | 248.38 MB/s |
| Upload 16 MiB | 238.68 MB/s | 183.50 MB/s |
| Download 4 KiB | 12.32 MB/s | 13.47 MB/s |
| Download 64 KiB | 143.20 MB/s | 206.56 MB/s |
| Download 1 MiB | 436.82 MB/s | 544.03 MB/s |
| Download 16 MiB | 771.10 MB/s | 801.38 MB/s |

| Operation | Couchbase Lite | OpenSSH + filesystem | Relative latency |
|---|---:|---:|---:|
| Metadata lifecycle | 2.08 ms | 0.41 ms | 5.1× |
| Random-offset overwrite | 1.49 ms | 0.18 ms | 8.2× |
| Append | 0.91 ms | 0.18 ms | 5.1× |
| Directory listing | 3.80 ms | 1.38 ms | 2.8× |
| Concurrent upload throughput | 128.42 MB/s | 414.81 MB/s | 3.2× lower |

The 16 MiB upload median favours Couchbase Lite in this run; this is a single runner/harness result and does not negate the small-file, metadata or mutation deficits. Download throughput remains below OpenSSH at all measured sizes. Full Sync was enabled for the primary Couchbase Lite results.

The new directory-listing result is materially better than the prior paired run's reported latency, but the runner CPU model changed from EPYC 7763 to EPYC 9V45. Therefore this is not a controlled before/after estimate of the prepared-query improvement. The valid conclusion is that the prepared-query implementation passes its regression and race gates, while its end-to-end listing path remains approximately 2.8× slower than the filesystem reference. Do not claim the cross-run delta as a measured optimisation gain.

### 24.2 Full Sync diagnostic

Disabling Full Sync only for diagnostic samples reduced median metadata lifecycle latency from approximately 2.08 ms to 1.32 ms, random-offset overwrite from 1.49 ms to 1.20 ms, and append from 0.91 ms to 0.60 ms. Small sequential uploads also improved, but remained behind OpenSSH. Full Sync remains enabled in the supported runtime configuration; the diagnostic does not justify weakening durability.

### 24.3 Directory-listing storage microbenchmark

For 256 entries, the native metadata projection measured approximately 2.92 ms, 461.6 KB/op and 3,892 allocations/op. The Go per-child document-fetch variant measured approximately 3.01 ms, 736.0 KB/op and 5,939–5,940 allocations/op. The native projection saves allocation volume and count, but only modestly improves latency. The end-to-end SFTP listing remains slower because the microbenchmark does not include the complete SFTP request path and OpenSSH reference.

### 24.4 Sparse chunk-index lookup

The retained sparse-index benchmark now confirms the sorted-index lookup at approximately 14 ns/op, versus approximately 29 μs/op for a map scan, with zero allocations in both cases. This is roughly a 2,000× lookup improvement for the isolated operation. It validates the algorithmic choice; it is not an end-to-end SFTP throughput claim.

### 24.5 Profiling and interpretation

The upload server CPU sample attributes 29.6% flat CPU to `runtime.cgocall`, 18.5% to `runtime.memmove`, 14.8% to `Syscall6`, and 7.4% to futex. The sample is short (270 ms sampled CPU) and directional. The upload allocation profile attributes 68.1% of allocation volume to SSH transport packet reads, 18.2% to the Couchbase chunk-buffer pool and 9.1% to dirty-chunk flush batching. The SSH packet copy preserves decrypted packet lifetime across cipher-buffer reuse and must not be removed without an explicit safe ownership mechanism.

### 24.6 Acceptance status

All CI workflows on documentation head `9fa5e01a91b35267bf702d59a054ba0a785dd9b2` completed successfully: core CI, storage/SFTP integration, OpenSSH interoperability, FUSE acceptance, end-to-end acceptance, container deployment acceptance, Kubernetes schema/image validation, live Kubernetes deployment with backup/restore, and package validation. The benchmark workflow #50056595699 also passed all steps and uploaded the raw artifact. No branches were created; `main` was not changed.


## Directory listing cache experiment

A process-local directory listing cache has been added behind the storage implementation. It caches the completed `storage.Entry` snapshot for up to one second, is bounded to 512 directories and 16,384 total cached entries, with a 4,096-entry per-directory ceiling and LRU eviction, and returns defensive slice copies. It is not authoritative storage and does not change SFTP protocol behaviour, file contents, write acknowledgement semantics, or Couchbase Lite Full Sync durability.

Correctness takes precedence over hit rate. Mutations conservatively advance a global cache epoch and clear cached listings. An in-flight query may populate the cache only if the epoch has not changed since the query began. Writer publication invalidates both before and after its durable transaction, preventing a stale query racing publication from surviving the commit. The global invalidation is intentionally conservative: one account's mutation can evict another account's cached listings, avoiding an unbounded per-account generation registry in this first iteration.

`BenchmarkStorageDirectoryListCached` measures the warm filesystem listing path; `BenchmarkStorageDirectoryQueryVariants` retains the uncached native projection baseline. Do not claim a performance gain until the paired benchmark artifact reports both, and retain the cache only if end-to-end LIST latency improves materially without regressions in mutation workloads or memory use.


## 25. Bounded directory-cache paired benchmark (2026-12-17)

The bounded process-local directory-list cache was evaluated in [paired benchmark workflow #50062116606](https://github.com/zharia/v-sftp/actions/runs/50062116606), on code commit `14ca190fd02b91a8e04ad93bf5dc644b6c896e8b`. The run compared v-sftp/Couchbase Lite with OpenSSH `internal-sftp` on the same Ubuntu 24.04 / AMD EPYC 9V74 runner (4 vCPU, Go 1.25.0, Couchbase Lite C 4.1.3). It used three repetitions at CPU settings 1 and 2, and retained the complete raw output, CPU/allocation profiles and resource reports in [artifact 17120643128](https://github.com/zharia/v-sftp/actions/runs/50062116606/artifacts/17120643128).

### 25.1 Warm directory-list result

The end-to-end SFTP directory-list benchmark repeatedly lists the same 256-entry directory, so it measures the warm-cache path after the initial fill. Median latency:

| CPU setting | v-sftp with cache | OpenSSH + filesystem | v-sftp latency advantage |
|---|---:|---:|---:|
| 1 | 0.965 ms | 1.574 ms | 1.63× faster (39% lower latency) |
| 2 | 1.031 ms | 1.642 ms | 1.59× faster (37% lower latency) |

The isolated storage microbenchmark reports the warm cache at 21.1–21.6 μs (CPU=1) and 18.3–18.4 μs (CPU=2), with 51,346–51,351 B/op and 26 allocs/op. The uncached native metadata-projection query measured 2.57–2.73 ms, 154,752 B/op and 788 allocs/op. This is an approximately 125–143× isolated latency reduction, 67% fewer allocated bytes and 97% fewer allocations for this warm 256-entry lookup. This is a microbenchmark comparison; the end-to-end SFTP improvement is the more relevant result and is approximately 1.6×.

The result validates retaining the cache for read-heavy repeated LIST workloads. It does not establish the same benefit under frequent mutations: invalidation is deliberately global, so a mutation in any account clears all cached directory snapshots. The one-second TTL is a backstop, not the consistency mechanism. The cache remains bounded, process-local and derived; Couchbase Lite remains authoritative.

### 25.2 Remaining filesystem comparison gaps

The same paired run shows that the cache does not address metadata or mutation costs. Pooled median operation latency (CPU=1 / CPU=2):

| Operation | v-sftp / Couchbase Lite | OpenSSH / filesystem | Relative latency |
|---|---:|---:|---:|
| Metadata lifecycle | 3.197 / 3.238 ms | 0.474 / 0.518 ms | 6.7× / 6.2× slower |
| Random-offset overwrite | 3.518 / 3.693 ms | 0.208 / 0.233 ms | 16.9× / 15.8× slower |
| Append | 2.391 / 2.098 ms | 0.205 / 0.229 ms | 11.7× / 9.2× slower |

Concurrent-upload throughput remains behind the filesystem reference: 39.97 versus 333.47 MB/s at CPU=1, and 150.41 versus 285.26 MB/s at CPU=2. The CPU=1 result is especially poor; retain the raw samples and do not generalise from a single concurrency median.

### 25.3 Full Sync diagnostic

The primary v-sftp results above retain Full Sync. A separate disposable-database run disabled Full Sync strictly for diagnosis. It reduced 4 KiB upload latency from 1.796 / 1.810 ms to 0.683 / 0.694 ms, 64 KiB upload from 1.262 / 1.382 ms to 0.956 / 0.940 ms, metadata lifecycle from 3.197 / 3.238 ms to 1.806 / 1.834 ms, random-offset overwrite from 3.518 / 3.693 ms to 1.471 / 1.489 ms, and append from 2.391 / 2.098 ms to 0.743 / 0.755 ms. The remaining gaps against OpenSSH are still material. These diagnostics do not provide the supported durability contract; Full Sync remains enabled in production configuration.

### 25.4 Profiling findings

The short concurrent server CPU profile attributes 57.1% of sampled CPU to `runtime.cgocall`, 12.5% to `Syscall6`, and 5.4% to memory movement. The upload server profile attributes 22.5% to `runtime.cgocall`, 20.0% to `Syscall6`, and 10.0% each to AES-GCM decryption and futex activity. These are short diagnostic samples, not production-wide attribution.

The concurrent server allocation profile is dominated by SSH transport packet reads (68.2%), SFTP allocator pages (10.3%) and the Couchbase chunk-buffer pool (7.8%). The upload allocation profile is similarly dominated by SSH packet reads (68.1%), then chunk-buffer pool allocations (18.1%) and blob-stream buffer allocation (9.1%). Do not remove the SSH decrypted-packet ownership copy: SFTP request workers outlive the cipher's reusable packet buffer. The next optimisation investigation should target CGo/native transaction crossings and storage buffer lifecycle, not unsafe SSH packet reuse.

### 25.5 CI acceptance

All six workflows for this benchmark commit passed: [core CI #50061988643](https://github.com/zharia/v-sftp/actions/runs/50061988643), [storage/protocol integration #50061988526](https://github.com/zharia/v-sftp/actions/runs/50061988526), [end-to-end OpenSSH acceptance #50061988544](https://github.com/zharia/v-sftp/actions/runs/50061988544), [live Kubernetes deployment and cold backup/restore #50061988579](https://github.com/zharia/v-sftp/actions/runs/50061988579), [package validation #50061988628](https://github.com/zharia/v-sftp/actions/runs/50061988628), and [paired benchmark #50062116606](https://github.com/zharia/v-sftp/actions/runs/50062116606). The benchmark artifact was uploaded successfully. All results are on `workstream/storage-adapter`; `main` was not changed and no branches were created.

### 25.6 Next optimisation work

1. Retain the bounded listing cache; it has now demonstrated an end-to-end warm LIST benefit, not merely a storage microbenchmark improvement.
2. Instrument metadata lifecycle and mutation operations by native call count, transaction duration, Full Sync commit duration and JSON/Fleece conversion time. The current short profiles show CGo as a major cost centre but do not isolate which calls dominate.
3. Inspect writer publication and random-offset update paths for redundant native lookups and transaction boundaries. Preserve atomic publication and durable acknowledgement semantics.
4. Do not implement path-resolution caching or narrower cache invalidation until mixed read/write measurements show that global invalidation is materially reducing hit rate.
5. Keep Full Sync enabled and keep the filesystem-backed OpenSSH comparison as the acceptance reference.


## 26. CompactFS end-to-end SFTP comparison (2026-12-18)

The CompactFS-backed SFTP server was compared directly with OpenSSH `internal-sftp` in [workflow #50200502731](https://github.com/zharia/v-sftp/actions/runs/50200502731), on commit `0e731414a9e5b7a4f7e98cff5477c0b7e3aa8469` on `workstream/storage-adapter`. Both workloads ran on the same Ubuntu 24.04 GitHub Actions runner (Intel Xeon 6975P-C, 4 vCPU, Go 1.25.0), over loopback TCP using the same Go SSH/SFTP client, payload generation and transfer sequence. The test covered 4 KiB, 64 KiB, 1 MiB and 16 MiB uploads and downloads, with three samples at each of `-cpu=1` and `-cpu=2`. The CompactFS server used a 64 MiB raw writeback cache and the production SFTP handler over the CompactFS filesystem adapter. The benchmark workflow completed successfully and uploaded artifact 17184420723.

### 26.1 Median end-to-end throughput

Values are medians of the three samples for each CPU setting, in MB/s. Positive relative values mean CompactFS-backed V-SFTP is faster.

| Direction | Size | CPUs | V-SFTP / CompactFS | OpenSSH | Relative |
|---|---:|---:|---:|---:|---:|
| Upload | 4 KiB | 1 | 12.64 | 20.89 | -39.5% |
| Upload | 4 KiB | 2 | 12.03 | 20.10 | -40.1% |
| Upload | 64 KiB | 1 | 138.58 | 223.94 | -38.1% |
| Upload | 64 KiB | 2 | 128.53 | 164.83 | -22.0% |
| Upload | 1 MiB | 1 | 331.00 | 336.45 | -1.6% |
| Upload | 1 MiB | 2 | 299.10 | 259.64 | +15.2% |
| Upload | 16 MiB | 1 | 368.74 | 344.02 | +7.2% |
| Upload | 16 MiB | 2 | 331.23 | 278.48 | +18.9% |
| Download | 4 KiB | 1 | 11.29 | 14.02 | -19.5% |
| Download | 4 KiB | 2 | 10.58 | 16.32 | -35.2% |
| Download | 64 KiB | 1 | 134.42 | 202.11 | -33.5% |
| Download | 64 KiB | 2 | 126.31 | 163.27 | -22.6% |
| Download | 1 MiB | 1 | 460.51 | 569.12 | -19.1% |
| Download | 1 MiB | 2 | 481.89 | 602.72 | -20.0% |
| Download | 16 MiB | 1 | 848.54 | 917.47 | -7.5% |
| Download | 16 MiB | 2 | 968.51 | 1,172.00 | -17.4% |

### 26.2 Interpretation

- Large uploads are competitive: V-SFTP is 7.2% faster at 16 MiB / one CPU and 18.9% faster at 16 MiB / two CPUs. At 1 MiB / two CPUs it is 15.2% faster; at one CPU it is effectively level (-1.6%).
- Small uploads remain the clearest deficit: 4 KiB is approximately 40% slower and 64 KiB is 22–38% slower.
- Downloads remain behind OpenSSH at every tested size. The gap narrows at 16 MiB / one CPU (7.5%) but widens at two CPUs (17.4%).
- Increasing the Go CPU setting does not consistently improve V-SFTP throughput. The 4 KiB and 64 KiB workloads are slower at two CPUs; 1 MiB and 16 MiB downloads improve, while large uploads decline.

This is a same-runner, loopback comparison, not a WAN or production storage benchmark. The result establishes the current end-to-end profile; it does not establish performance on remote object backends, cold storage, or concurrent production workloads. Do not combine these CompactFS measurements with the historical Couchbase Lite measurements in sections 22–25.

### 26.3 Acceptance

The benchmark job passed every step: Go setup, native link dependency setup, environment capture, isolated OpenSSH preparation, CompactFS V-SFTP transfer benchmark, OpenSSH transfer benchmark and artifact upload. Artifact 17184420723 contains the raw outputs and resource reports. The broader core, integration, package, container and Kubernetes acceptance suite had passed on the preceding code head `eb2073f881e6572502d0b53015e09ad63e98ce81`; the trigger-only commit `0e731414a9e5b7a4f7e98cff5477c0b7e3aa8469` ran only the SFTP throughput workflow.

### 26.4 Next engineering focus

The next optimisation work should target the observed transfer-path deficits, not reopen backend selection. Prioritise small-file upload latency and download throughput. Preserve the current durability and atomic-publication contract. Any claimed improvement must be visible in the same end-to-end SFTP workload, not inferred from a storage microbenchmark.


## 27. Durability-aligned SFTP comparison — 18 December 2026

The paired SFTP transfer harness now aligns the file-data durability boundary more closely. V-SFTP's successful writer `CLOSE` is already the durable staged-publication boundary. The OpenSSH file-backed baseline now issues `fsync@openssh.com` before `CLOSE`; the V-SFTP side does not issue that extension because its server does not advertise it and its durable `CLOSE` already provides the required commit boundary.

Run: [SFTP throughput #50385654210](https://github.com/zharia/v-sftp/actions/runs/50385654210), code/harness commit `5ee4e6580a1a6eaf9665cef9b8f0856f55a391aa`.

The workflow completed successfully. The runner exhibited substantial within-run variance, especially for small and medium transfers, so these numbers are retained as diagnostic evidence rather than used to claim a performance win or regression. Large transfers still show V-SFTP competitive upload throughput, while downloads remain behind the OpenSSH baseline in this run. A production optimisation should not be accepted from this noisy sample; repeat on a controlled, otherwise idle runner before changing the storage chunking or read path.

The benchmark is not a complete durability equivalence: OpenSSH's file fsync does not establish the same parent-directory namespace publication guarantee as V-SFTP's durable atomic rename. That distinction remains explicit.
