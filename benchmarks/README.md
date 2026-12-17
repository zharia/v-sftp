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
- Couchbase Lite storage-layer write, read, range-read and namespace microbenchmarks.

The OpenSSH comparison runs the end-to-end SFTP workload set. The storage microbenchmarks are intentionally labelled separately; they are not presented as an apples-to-apples comparison with filesystem syscalls.

## Execution and evidence

The batch is gated behind the correctness and deployment acceptance workflows. It records the commit, UTC timestamp, Go version, kernel, CPU, memory, filesystem capacity and Couchbase Lite package versions. Raw Go benchmark output and process resource-usage reports are uploaded as a 90-day workflow artifact.

Benchmark command parameters are fixed at three repetitions, 300 ms per benchmark sample and CPU settings 1 and 2. These are a comparative CI baseline, not a substitute for a dedicated production hardware soak. Repeat on the intended deployment hardware before making capacity or latency commitments.

## Latest benchmark evidence

The latest successful paired run is [workflow #50023866321](https://github.com/zharia/v-sftp/actions/runs/50023866321), benchmark commit `4c1daaf887c3b12e2bf0fe1932b04f551d7a6c83`. It ran on Ubuntu 24.04 / AMD EPYC 9V74 (4 vCPU), Go 1.25.0 and Couchbase Lite C 4.1.3. The raw artifact contains the full sample output, environment, resource usage, commit-batch statistics and client/server CPU and allocation profiles.

The principal result is near parity for 16 MiB uploads (152–160 MB/s v-sftp versus 151–156 MB/s OpenSSH), while 4 KiB uploads remain 9–16× slower by latency. Metadata lifecycle is 5–9.5× slower, random-offset writes 7.7–9.1× slower, and append 5.1–5.5× slower. Large downloads are 10–13% slower. The detailed medians and profiling interpretation are recorded in [BENCHMARKS.md](../BENCHMARKS.md).

The separate Full Sync diagnostic is deliberately non-production and is not part of the primary OpenSSH comparison. It now includes 4 KiB and 64 KiB sequential uploads alongside metadata, random-write, append and concurrent-upload workloads. Full Sync remains enabled in the supported runtime configuration.

## Interpretation cautions

- Loopback removes network distance and congestion; production network performance will differ.
- OpenSSH's filesystem cache and Couchbase Lite's page/blob caches are both part of the measured systems. The workflow does not claim cold-cache performance.
- The CI runner is shared infrastructure; small differences should not be over-interpreted.
- Compare throughput, ns/op, bytes/op and allocations/op together. A faster transfer result alone does not establish superior durability, crash semantics or operational reliability.
- The full-sync durability configuration remains in force; benchmark results must not be obtained by weakening durability guarantees.
