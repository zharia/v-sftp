# SFTP performance benchmark batch

The benchmark workflow compares the same Go SFTP client workload against:

1. **v-sftp** — the project's SSH/SFTP server backed by Couchbase Lite C documents and database-resident blobs.
2. **OpenSSH** — OpenSSH `sshd` using `internal-sftp` and ordinary file-backed storage on the same GitHub-hosted runner.

Both endpoints are loopback TCP services on the same runner. This deliberately removes WAN variance and makes the result a local server/storage comparison, not an Internet throughput claim. The same client library, payload generator, operation ordering, benchmark durations, repetition count and CPU settings are used for both endpoints.

## Workload coverage

- Sequential upload and download: 4 KiB, 64 KiB, 1 MiB and 16 MiB.
- Metadata/namespace workload: create, write, close, stat, rename and remove.
- Random-offset overwrite against a 1 MiB file.
- Append workload.
- Parallel independent 64 KiB uploads.
- Couchbase Lite storage-layer write, read, range-read and namespace microbenchmarks.\n- CompactFS adapter storage-layer write/read at 4 KiB, 64 KiB, 1 MiB and 16 MiB; namespace create/stat/rename/remove; and parallel independent uploads. The benchmark uses the pinned local-only CompactFS configuration and its configured local raw-writeback sync boundary.

The OpenSSH comparison runs the end-to-end SFTP workload set. Couchbase Lite and CompactFS storage microbenchmarks are reported separately from the end-to-end SFTP results. They exercise their respective V-SFTP storage adapters and publication contracts; they are not presented as an apples-to-apples comparison with raw filesystem syscalls. CompactFS is still an evaluation backend and its local raw-writeback acknowledgement must not be conflated with backend object-drain completion.

## Execution and evidence

The batch is gated behind the correctness and deployment acceptance workflows. It records the commit, UTC timestamp, Go version, kernel, CPU, memory, filesystem capacity and Couchbase Lite package versions. Raw Go benchmark output and process resource-usage reports are uploaded as a 90-day workflow artifact.

Benchmark command parameters are fixed at three repetitions, 300 ms per benchmark sample and CPU settings 1 and 2. These are a comparative CI baseline, not a substitute for a dedicated production hardware soak. Repeat on the intended deployment hardware before making capacity or latency commitments.

## Latest benchmark evidence

The latest successful paired run is [workflow #50028102782](https://github.com/zharia/v-sftp/actions/runs/50028102782), benchmark commit `997bab821ce02a93e4450c445d3c699a2a3f8875`. It ran on Ubuntu 24.04 / AMD EPYC 7763 (4 vCPU), Go 1.25.0 and Couchbase Lite C 4.1.3. The raw artifact contains the full sample output, environment, resource usage, commit-batch statistics and client/server CPU and allocation profiles.

The writer-open preflight removal narrowed the paired 4 KiB upload gap to 2.3–2.4× and 64 KiB to 1.9–2.0×. Metadata lifecycle remains about 4× slower, random-offset writes 5.8–6.2×, and append 3.7–3.9×. 16 MiB uploads are 21–22% slower and downloads 10–11% slower on this runner. The previous baseline ran on a different EPYC model, so cross-run comparisons are directional only. The detailed medians and profiling interpretation are recorded in [BENCHMARKS.md](../BENCHMARKS.md).

The separate Full Sync diagnostic is deliberately non-production and is not part of the primary OpenSSH comparison. It now includes 4 KiB and 64 KiB sequential uploads alongside metadata, random-write, append and concurrent-upload workloads. On the latest run, Full Sync added about 0.3–0.4 ms to 4 KiB and 64 KiB uploads; disabling it did not eliminate the remaining namespace/metadata gap. Full Sync remains enabled in the supported runtime configuration.

## Interpretation cautions

- Loopback removes network distance and congestion; production network performance will differ.
- OpenSSH's filesystem cache and Couchbase Lite's page/blob caches are both part of the measured systems. The workflow does not claim cold-cache performance.
- The CI runner is shared infrastructure; small differences should not be over-interpreted.
- Compare throughput, ns/op, bytes/op and allocations/op together. A faster transfer result alone does not establish superior durability, crash semantics or operational reliability.
- The full-sync durability configuration remains in force; benchmark results must not be obtained by weakening durability guarantees.
\n## CompactFS evaluation status\n\nThe benchmark workflow now executes `BenchmarkCompactFSAdapter*` alongside the existing Couchbase Lite storage microbenchmarks and preserves its raw output as `storage-benchmark-compactfs.txt`. This first comparison is intended to expose adapter and engine costs, not to establish adoption. It does not yet cover 100k/1m/10m namespace residency, cold-cache runs, OS crash, or power-loss durability. Those remain separate qualification gates.\n