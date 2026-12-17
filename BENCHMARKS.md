# Storage benchmarks

The current filesystem data plane is Couchbase Lite C. The Go benchmark suite measures the actual storage contract implementation; historical SQLite/PostgreSQL filesystem benchmark results are obsolete and have been retired with that implementation.

## Current Go benchmarks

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

## Interpretation

- Write benchmarks include chunk creation, staged persistence and atomic publication.
- Read benchmarks use a stable open reader; they do not include reader-open cost on every iteration.
- Range-read benchmarks measure bounded reads from the middle of a file.
- Namespace benchmarks include the document transactions required for each operation.
- Allocation counts matter alongside elapsed time: sparse files should consume metadata proportional to populated chunks, not logical file size.
- The benchmark suite is not an end-to-end SFTP benchmark; it excludes SSH encryption, packet framing, network latency and client behaviour.

## Paired SFTP/OpenSSH comparison

The current paired workflow runs the same Go SFTP client, payloads and operation sequence against v-sftp/Couchbase Lite and OpenSSH/internal-sftp on the same Ubuntu runner over loopback TCP. It captures the environment, process resource usage, server commit-batch statistics, allocation profiles and CPU profiles. The primary comparison retains v-sftp's default Couchbase Lite Full Sync durability.

### Latest run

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
