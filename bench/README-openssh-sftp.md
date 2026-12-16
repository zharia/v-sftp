OpenSSH SFTP storage comparison

Compares v-sftp + SQLite with OpenSSH internal-sftp + ordinary filesystem files. SQLite connections use a 10-second busy timeout configured in the DSN, so the setting applies to every physical pooled connection. Both are exercised by the same OpenSSH sftp client on the same Linux runner. Client buffer, outstanding request count, key type, payload, directions and repetitions are held constant; compression is disabled.

Workloads: 4 KiB, 1 MiB, 8 MiB and 32 MiB; ten upload and ten download samples per backend and size by default (configurable with BENCH_REPEATS). Every download is SHA-256 verified. raw.csv contains individual samples and summary.json contains medians.

Timing includes a fresh SSH handshake, authentication, SFTP subsystem startup and transfer. This measures user-visible SFTP operations, not isolated storage API calls. Small-file measurements include proportionally more session overhead.

Both servers share the runner, kernel, local backing volume and page cache. This controls machine variance but does not model remote PostgreSQL, cold-cache operation or concurrent multi-client load. CI results are relative regression evidence, not production SLAs. Database allocated pages and filesystem allocated blocks are reported separately; they are not logical payload sizes.

SQLite's busy timeout is 10 seconds on every pooled connection. The workflow's manual dispatch exposes `DELETE` (default) and experimental `WAL` journal modes; ordinary pushes and scheduled runs retain `DELETE`. The selected mode is recorded in `concurrency-summary.json`. WAL is being evaluated as a controlled experiment, not adopted as the production default.

The workflow runs on relevant changes to the benchmark/storage code on workstream/admin-tui, weekly, or by manual dispatch. It starts a real v-sftp daemon and an isolated OpenSSH internal-sftp server, provisions the same Ed25519 public key on both, then runs the OpenSSH client against each endpoint.
## Persistent-session mode

The same run also measures a sustained-transfer mode. For each backend and repetition (ten by default), the client opens one SFTP session for the upload direction and one for the download direction. Each session transfers all four payload sizes (4 KiB, 1 MiB, 8 MiB and 32 MiB). The report records aggregate payload throughput and elapsed time per direction; it deliberately does not attribute a batch duration to individual files.

This mode amortises SSH negotiation and subsystem startup across four transfers. It complements, rather than replaces, the fresh-session results, which represent independent user-visible SFTP operations. The persistent-session samples and medians are in `summary.json` under `persistent_session_samples` and `persistent_session_summary`. All four downloaded files per session are SHA-256 verified.

Persistent-mode throughput is an aggregate across a mixed-size batch. It should not be compared directly with any single-file row in the fresh-session table.

## Concurrent-client mode

The workflow also runs `bench/openssh-sftp-concurrency.py` at concurrency levels 1, 2 and 4, with ten repetitions per level and backend. Each worker uses one persistent SFTP session to upload the four test files, then one persistent session to download them. Workers in a phase run simultaneously; upload and download are measured as separate phases. Every downloaded file is SHA-256 verified.

The report records aggregate throughput (total bytes across workers divided by phase wall time), each worker's session duration, and the distribution across repeated aggregate samples (minimum, median, p95, maximum and standard deviation). The p95 is a percentile of ten run-level throughput observations, not per-request latency. This workload is intended to expose contention and throughput scaling; it does not yet measure per-operation latency percentiles or model multiple independent database hosts.

Raw samples and summaries are written to `concurrency-raw.csv` and `concurrency-summary.json` in artifact `openssh-sftp-storage-comparison-N`. The workflow raises the benchmark-only authentication attempt limit to avoid throttling the test harness; the daemon's default limit is unchanged.

## Latest verified ten-repetition CI result

Run [#32](https://github.com/zharia/v-sftp/actions/runs/49690067234), commit `fa5a75c0f7c327e04d91e2da4588f2d2045a1e9e`, completed successfully on 2026-12-16. Core CI [#956](https://github.com/zharia/v-sftp/actions/runs/49690067039) passed on the same commit. The benchmark artifact is `openssh-sftp-storage-comparison-32`. All 80 fresh-session downloads, 20 persistent-session batch downloads and 60 concurrent-client downloads passed SHA-256 verification. Each concurrency/backend combination has ten samples. SQLite reports journal mode `delete` and `integrity_check: ok`; neither `SQLITE_BUSY`, `SQLITE_LOCKED`, nor database-locked errors appeared in the v-sftp logs.

### Fresh session per transfer

Median throughput in MiB/s (minimum–maximum across ten samples):

| Payload | Backend | Upload median (range) | Download median (range) |
|---:|---|---:|---:|
| 4 KiB | v-sftp / SQLite | 0.040 (0.026–0.067) | 0.042 (0.041–0.042) |
| 4 KiB | OpenSSH / filesystem | 0.023 (0.023–0.023) | 0.023 (0.022–0.023) |
| 1 MiB | v-sftp / SQLite | 9.159 (1.950–14.342) | 9.795 (9.683–10.051) |
| 1 MiB | OpenSSH / filesystem | 5.631 (5.605–5.693) | 5.734 (5.683–5.749) |
| 8 MiB | v-sftp / SQLite | 38.328 (37.634–47.376) | 58.345 (56.776–83.084) |
| 8 MiB | OpenSSH / filesystem | 30.531 (30.229–30.724) | 42.651 (41.540–42.975) |
| 32 MiB | v-sftp / SQLite | 60.159 (23.747–66.109) | 126.375 (125.110–149.696) |
| 32 MiB | OpenSSH / filesystem | 107.644 (103.612–108.676) | 140.836 (128.819–148.220) |

SQLite leads the medians at 1 MiB and 8 MiB, while OpenSSH leads at 32 MiB. The 1 MiB SQLite upload and 32 MiB SQLite upload ranges are wide; the median alone conceals meaningful run-to-run variability.

### Persistent SFTP session

Each sample transfers 42,995,712 bytes in one upload session and one download session. Median aggregate throughput across ten samples:

| Backend | Upload | Download |
|---|---:|---:|
| v-sftp / SQLite | 61.698 MiB/s | 133.516 MiB/s |
| OpenSSH / filesystem | 131.617 MiB/s | 169.694 MiB/s |

OpenSSH is approximately 2.13× faster on upload and 1.27× on download for this mixed-size persistent batch.

### Concurrent SFTP sessions

Median aggregate throughput in MiB/s, ten repetitions at each level:

| Concurrent workers | Backend | Upload | Download |
|---:|---|---:|---:|
| 1 | v-sftp / SQLite | 61.318 | 132.685 |
| 1 | OpenSSH / filesystem | 131.773 | 163.428 |
| 2 | v-sftp / SQLite | 56.023 | 171.885 |
| 2 | OpenSSH / filesystem | 230.664 | 268.569 |
| 4 | v-sftp / SQLite | 63.292 | 184.801 |
| 4 | OpenSSH / filesystem | 332.817 | 389.338 |

From one to four workers, SQLite aggregate upload throughput rises only about 3.2%, and download throughput about 39.3%. OpenSSH rises about 152.7% on upload and 138.3% on download. At four workers, OpenSSH's aggregate throughput is approximately 5.26× SQLite on upload and 2.11× on download. SQLite's two-worker upload median is lower than its one-worker median, consistent with a write-side contention ceiling; this benchmark does not isolate lock waiting from SQL execution or chunk staging.

The busy-timeout correction has therefore achieved reliable completion for this workload, but it has not resolved the write-scaling deficit. No journal-mode optimisation is demonstrated by this run: the storage report confirms `DELETE` mode. WAL remains an unexecuted manual experiment, not a performance claim or production recommendation.

### Storage footprint

Post-workload measurement includes both baseline and concurrent test files:

| Measurement | SQLite | OpenSSH filesystem |
|---|---:|---:|
| Logical/allocated bytes | 3,969,052,672 | 3,869,614,080 |
| Files | 1 database | 360 files |

SQLite used 4 KiB pages, 969,007 total pages and 8,333 freelist pages (34,131,968 bytes). Live table/index pages occupied 3,934,916,608 bytes, approximately 1.69% above the OpenSSH payload. The physical database file was approximately 2.57% larger. SQLite `integrity_check` returned `ok`.

Artifact `openssh-sftp-storage-comparison-32` contains raw fresh-session and concurrent samples, summaries, storage accounting and server diagnostics. Run #27 below is retained as the preceding verified comparison.

## Previous verified ten-repetition CI result

Run [#27](https://github.com/zharia/v-sftp/actions/runs/49671057248), commit `429f706d7f31e0e562645bb6c3bf44a9517bf134`, completed successfully on 2026-12-15. It includes the fresh-session, persistent-session and concurrent-client workloads. All 80 fresh-session downloads, 20 persistent-session batch downloads and 60 concurrent-client downloads passed SHA-256 verification. The concurrent workload completed ten repetitions for each backend at 1, 2 and 4 workers. SQLite `integrity_check` returned `ok`.

### Fresh session per transfer

Median throughput in MiB/s, with observed minimum–maximum across ten samples:

| Payload | Backend | Upload median (range) | Download median (range) |
|---:|---|---:|---:|
| 4 KiB | v-sftp / SQLite | 0.040 (0.026–0.066) | 0.041 (0.040–0.068) |
| 4 KiB | OpenSSH / filesystem | 0.019 (0.018–0.019) | 0.019 (0.018–0.019) |
| 1 MiB | v-sftp / SQLite | 8.676 (8.511–13.085) | 9.193 (9.013–9.303) |
| 1 MiB | OpenSSH / filesystem | 4.709 (4.678–4.733) | 4.702 (4.674–4.713) |
| 8 MiB | v-sftp / SQLite | 38.053 (27.915–39.799) | 49.027 (48.390–64.954) |
| 8 MiB | OpenSSH / filesystem | 33.647 (23.150–34.200) | 33.830 (28.090–34.100) |
| 32 MiB | v-sftp / SQLite | 64.583 (27.770–72.260) | 92.601 (91.790–105.940) |
| 32 MiB | OpenSSH / filesystem | 102.525 (75.820–103.320) | 102.243 (100.710–102.900) |

In this run SQLite has the higher median at 1 MiB and 8 MiB, while OpenSSH leads at 32 MiB. These are complete fresh SSH/SFTP operation measurements, including handshake and subsystem startup. The ranges are material, particularly for 32 MiB SQLite upload and OpenSSH upload; do not treat one run's median as a deterministic rate.

### Persistent SFTP session

Each sample transfers a mixed batch of 4 KiB + 1 MiB + 8 MiB + 32 MiB (42,995,712 bytes) over one upload session and one download session. Median aggregate throughput, with observed minimum–maximum across ten samples:

| Backend | Upload median (range) | Download median (range) |
|---|---:|---:|
| v-sftp / SQLite | 63.598 MiB/s (62.338–67.882) | 96.914 MiB/s (93.599–107.397) |
| OpenSSH / filesystem | 116.905 MiB/s (89.333–120.259) | 117.142 MiB/s (111.896–119.277) |

OpenSSH leads persistent aggregate throughput by approximately 83.8% on upload and 20.9% on download in this run. This mixed-batch rate amortises connection setup and must not be compared directly with a single-file row above.

### Concurrent SFTP sessions

Each worker uses one persistent SFTP session for upload and one for download, transferring the four-file mixed batch in each direction. The ten repeated samples at each concurrency level report aggregate throughput across all workers.

Median aggregate throughput in MiB/s:

| Concurrent workers | Backend | Upload | Download | Per-worker upload | Per-worker download |
|---:|---|---:|---:|---:|---:|
| 1 | v-sftp / SQLite | 63.554 | 97.319 | 63.554 | 97.319 |
| 1 | OpenSSH / filesystem | 91.101 | 117.556 | 91.101 | 117.556 |
| 2 | v-sftp / SQLite | 66.018 | 116.089 | 33.009 | 58.045 |
| 2 | OpenSSH / filesystem | 161.761 | 185.300 | 80.881 | 92.650 |
| 4 | v-sftp / SQLite | 67.756 | 121.169 | 16.939 | 30.292 |
| 4 | OpenSSH / filesystem | 224.112 | 242.853 | 56.028 | 60.713 |

The distinction between aggregate and per-worker throughput is consequential. From one to four workers, SQLite aggregate upload throughput rises only about 6.6% and download throughput about 24.5%. OpenSSH aggregate upload rises about 146% and download about 107%. At four workers, OpenSSH's median aggregate throughput is about 3.31× SQLite on upload and 2.00× on download.

This is evidence of a concurrency-scaling weakness in the current SQLite-backed write path, despite the corrected initialisation race. The 10-second SQLite busy timeout prevents transient lock acquisition from immediately aborting session setup; it does not make SQLite a multi-writer database. The benchmark does not yet isolate lock-wait time from SQL execution, chunk staging, or filesystem/cache effects, so those remain hypotheses to profile rather than asserted root causes.

Median per-worker session durations (seconds), aggregated across repetitions:

| Workers | Backend | Upload session | Download session |
|---:|---|---:|---:|
| 1 | v-sftp / SQLite | 0.645 | 0.421 |
| 1 | OpenSSH / filesystem | 0.450 | 0.348 |
| 2 | v-sftp / SQLite | 1.114 | 0.695 |
| 2 | OpenSSH / filesystem | 0.504 | 0.436 |
| 4 | v-sftp / SQLite | 1.779 | 1.307 |
| 4 | OpenSSH / filesystem | 0.688 | 0.653 |

The growth in SQLite worker session duration as other writers are added is consistent with contention in its write path. These are whole-session durations, however, not direct measurements of SQLite lock-wait time.

The reported p95 uses the nearest-rank definition. With only ten run-level samples, p95 resolves to the maximum observation; it is not a per-request latency percentile. The raw worker durations are retained, but no individual SFTP request latency histogram is produced.

### Storage footprint

Post-workload measurement after both baseline and concurrent workloads:

| Measurement | SQLite | OpenSSH filesystem |
|---|---:|---:|
| Stored objects/files | 1 database | 360 files |
| Logical bytes | 3,969,064,960 | 3,869,614,080 |
| Allocated bytes | 3,969,064,960 | 3,869,614,080 |

SQLite used 4,096-byte pages, with 969,010 total pages and 8,336 freelist pages (34,144,256 reusable bytes). Non-freelist database pages occupied 3,934,920,704 bytes; dbstat table/index pages occupied 3,934,916,608 bytes, approximately 1.69% above the OpenSSH payload. The physical SQLite file is approximately 2.57% larger than the OpenSSH payload, including database structure and reusable pages. SQLite `integrity_check` returned `ok`.

These storage totals include the concurrent benchmark's additional workload; do not compare them as if they were the baseline-only footprint reported in run #24.

Artifact `openssh-sftp-storage-comparison-27` contains `raw.csv`, `summary.json`, `concurrency-raw.csv`, `concurrency-summary.json`, `storage-footprint.json` and server diagnostics. The baseline-only ten-repetition result from run #24 is retained below as historical comparison evidence.

---

## Historical three-repetition result (run #22)


Run [#22](https://github.com/zharia/v-sftp/actions/runs/49663705648), commit `9c5697123ba3e84d788f0d8c37a60807e0ee9702`, completed successfully on 2026-12-15. All fresh-session and persistent-session downloads passed SHA-256 verification.

### Fresh session per transfer

Median throughput, MiB/s (three repetitions):

| Payload | Backend | Upload | Download |
|---:|---|---:|---:|
| 4 KiB | v-sftp / SQLite | 0.041 | 0.042 |
| 4 KiB | OpenSSH / filesystem | 0.022 | 0.022 |
| 1 MiB | v-sftp / SQLite | 9.600 | 9.868 |
| 1 MiB | OpenSSH / filesystem | 5.489 | 5.525 |
| 8 MiB | v-sftp / SQLite | 50.641 | 58.983 |
| 8 MiB | OpenSSH / filesystem | 29.483 | 41.895 |
| 32 MiB | v-sftp / SQLite | 95.153 | 130.204 |
| 32 MiB | OpenSSH / filesystem | 105.482 | 133.560 |

Fresh-session measurements include SSH negotiation, authentication and SFTP subsystem startup. The 32 MiB result is close: OpenSSH is faster on upload and download, while v-sftp leads the smaller-file medians in this run. These are three-sample CI medians, not evidence of a general performance advantage.

### Persistent SFTP session

Each sample transfers the same mixed batch (4 KiB + 1 MiB + 8 MiB + 32 MiB; 42,995,712 bytes) over one upload session and one download session. Median aggregate throughput:

| Backend | Upload | Download |
|---|---:|---:|
| v-sftp / SQLite | 97.436 MiB/s | 137.931 MiB/s |
| OpenSSH / filesystem | 129.473 MiB/s | 161.446 MiB/s |

All six persistent-session samples report `sha256_verified: true`. OpenSSH leads aggregate throughput in this run by approximately 33% on upload and 17% on download. This comparison amortises connection setup; it is not directly comparable with the per-file fresh-session table.

### Storage footprint

The post-workload storage report measured 257,974,272 bytes of OpenSSH payload. SQLite's live table pages occupied 262,373,376 bytes, approximately 1.71% more than that payload. The SQLite database file itself occupied 296,505,344 bytes, including 34,131,968 bytes on the freelist (reusable pages). SQLite `integrity_check` returned `ok`. The physical database-file size therefore overstates live data by including reusable free pages; it should not be used as the direct payload-overhead comparison.

Artifact `openssh-sftp-storage-comparison-22` contains `raw.csv`, `summary.json`, `storage-footprint.json`, and server diagnostics. The full report is the authoritative source for individual samples and page accounting.


## Controlled SQLite WAL experiment — run #39

Run [#39](https://github.com/zharia/v-sftp/actions/runs/49695745372), commit `ebe1e208ebf4a30074df42345e84050dbb66ad5d`, completed successfully on 2026-12-16 from `experiment/sqlite-wal`. It changes only the benchmark journal mode relative to the DELETE-mode run [#38](https://github.com/zharia/v-sftp/actions/runs/49694333220): WAL was confirmed in both the concurrency summary and SQLite PRAGMA inspection. The production branch and its DELETE default were not changed.

All 80 fresh-session downloads, 20 persistent-session batch downloads, and 60 concurrent downloads passed SHA-256 verification. The run produced 360 write-diagnostic samples covering 3,869,614,080 uploaded bytes. SQLite `integrity_check` returned `ok`; no `SQLITE_BUSY`, `SQLITE_LOCKED`, database-locked, panic, or error strings appeared in the v-sftp stdout log.

### WAL versus DELETE

Median aggregate throughput (MiB/s):

| Workers | Backend | DELETE upload | WAL upload | DELETE download | WAL download |
|---:|---|---:|---:|---:|---:|
| 1 | v-sftp / SQLite | 100.70 | 83.26 | 138.24 | 138.13 |
| 2 | v-sftp / SQLite | 109.31 | 76.76 | 179.72 | 180.93 |
| 4 | v-sftp / SQLite | 112.55 | 54.73 | 190.86 | 219.19 |
| 1 | OpenSSH / filesystem | 130.30 | 131.11 | 173.65 | 169.99 |
| 2 | OpenSSH / filesystem | 227.21 | 229.14 | 273.94 | 269.79 |
| 4 | OpenSSH / filesystem | 327.12 | 324.13 | 378.44 | 380.04 |

WAL did not improve SQLite upload throughput in this workload. At four workers, its median upload rate was 54.73 MiB/s versus 112.55 MiB/s in DELETE mode (51.4% lower); at one worker it was 17.3% lower. Four-worker download throughput was higher under WAL (219.19 versus 190.86 MiB/s), but this does not offset the write regression for an SFTP storage backend.

The fresh-session 32 MiB SQLite upload median fell from 100.22 to 80.44 MiB/s; the persistent-session aggregate upload median fell from 105.44 to 89.61 MiB/s. OpenSSH measurements remained broadly stable between runs, which argues against a general runner-wide slowdown as the explanation.

### Write-path diagnostics and storage

The 360 diagnostic samples show the principal regression in commit work:

| Accumulated diagnostic phase | DELETE #38 | WAL #39 |
|---|---:|---:|
| Staging flush lease fence | 22.42 s | 25.55 s |
| Staging upsert execution | 9.59 s | 10.47 s |
| Staging transaction commits | 6.75 s | 22.05 s |
| Final publication SQL | 7.82 s | 8.59 s |
| Final publication commits | 2.63 s | 15.95 s |
| Total WriteAt duration | 40.16 s | 59.79 s |

These are accumulated per-upload phase durations, not wall-clock elapsed time. Fence timings include SQLite write-lock acquisition delay plus the lease-fencing UPDATE; they are not pure lock-wait measurements. WAL's staging and publication commit totals were substantially higher in this run.

After the workload, WAL mode left a 216,979,832-byte `-wal` file and a 425,984-byte `-shm` file alongside the 3,969,146,880-byte database. The total SQLite footprint was 4,186,552,696 bytes. The WAL had not been checkpointed/truncated at the point of measurement. The live table pages were 1.0169× the OpenSSH payload size, the same ratio as DELETE; the extra footprint was principally the retained WAL.

**Decision:** reject WAL as the default for this workload. Keep production on DELETE mode. This is a workload-specific result, not a claim that WAL is universally slower; WAL's reader/writer concurrency benefit does not create multiple simultaneous SQLite writers, and this upload-heavy path is commit-sensitive. Any later reconsideration should include explicit checkpoint policy and checkpointed-footprint measurement.


## Controlled 4 MiB SQLite write-buffer experiment — run #40

Run [#40](https://github.com/zharia/v-sftp/actions/runs/49698803124), commit `5411ac07f6ada00bfb020f60081d2faee65c31f8`, completed successfully on `experiment/sqlite-buffer-4m`. The only application change from the 1 MiB DELETE-mode baseline [#38](https://github.com/zharia/v-sftp/actions/runs/49694333220) was increasing the SQLite staging write-buffer limit to 4 MiB. Journal mode remained DELETE. The experiment is isolated; production remains at 1 MiB.

All 80 fresh-session downloads and 60 concurrent downloads passed SHA-256 verification. The artifact contains 360 diagnostic upload samples; SQLite integrity_check returned `ok`; no `SQLITE_BUSY`, `SQLITE_LOCKED`, database-locked, panic, or error strings appeared in the v-sftp stdout log. Storage remained 3,969,056,768 logical/allocated SQLite bytes versus 3,869,614,080 bytes for OpenSSH filesystem payloads.

### Throughput

Median aggregate concurrency throughput (MiB/s):

| Workers | Backend | 1 MiB upload | 4 MiB upload | 1 MiB download | 4 MiB download |
|---:|---|---:|---:|---:|---:|
| 1 | v-sftp / SQLite | 100.70 | 99.56 | 138.24 | 139.09 |
| 2 | v-sftp / SQLite | 109.31 | 110.78 | 179.72 | 177.50 |
| 4 | v-sftp / SQLite | 112.55 | 113.35 | 190.86 | 190.96 |
| 1 | OpenSSH / filesystem | 130.30 | 131.94 | 173.65 | 174.11 |
| 2 | OpenSSH / filesystem | 227.21 | 232.09 | 273.94 | 274.80 |
| 4 | OpenSSH / filesystem | 327.12 | 327.25 | 378.44 | 384.20 |

Persistent-session SQLite throughput was 100.22 MiB/s upload and 141.01 MiB/s download, compared with 105.44 and 138.53 MiB/s in run #38. Fresh-session 32 MiB SQLite upload was 96.51 MiB/s versus 100.22 MiB/s in #38. The concurrency results are effectively flat; they do not demonstrate a material end-to-end throughput gain.

### Write-path effect

The 4 MiB threshold reduced staging flushes from 3,690 to 900 (75.6% fewer). Per-upload median flush counts were 0 for 1 MiB files, 2 for 8 MiB files, and 8 for 32 MiB files, versus 1, 8, and 32 respectively under the 1 MiB setting.

Accumulated phase times across 360 diagnostic uploads:

| Phase | 1 MiB #38 | 4 MiB #40 |
|---|---:|---:|
| Staging flush lease fence | 22.42 s | 20.37 s |
| Staging upsert execution | 9.59 s | 10.01 s |
| Staging transaction commits | 6.75 s | 3.80 s |
| Final publication SQL | 7.82 s | 8.05 s |
| Final publication commits | 2.63 s | 3.64 s |
| Total WriteAt duration | 40.16 s | 35.82 s |

These are accumulated per-upload phase durations, not wall-clock elapsed time; `flush_fence_ms` includes lock acquisition delay plus the lease-fencing UPDATE. Aggregate sums alone obscure payload-level tails: for 32 MiB uploads, median `WriteAt` rose from 146.92 ms to 191.99 ms and median accumulated fence time per upload rose from 8.36 ms to 78.44 ms in this single run. This is a reason to require a repeat before drawing conclusions.

**Provisional decision:** do not change the production 1 MiB default. The 4 MiB threshold materially reduces flush/commit count and accumulated staging commit time, but did not improve end-to-end throughput in run #40 and showed an adverse 32 MiB diagnostic median. A second same-configuration run is being used to test repeatability before accepting or rejecting the buffer change.


## 4 MiB SQLite buffer repeatability check — run #41

Run [#41](https://github.com/zharia/v-sftp/actions/runs/49698852252), commit `534f9b4fb744b9708227239b4765a80d3a9bd67d`, completed successfully on 2026-12-16 from `experiment/sqlite-buffer-4m`. This repeated the same 4 MiB buffer experiment as run [#40](https://github.com/zharia/v-sftp/actions/runs/49698803124); the intervening commit only annotated the experiment. The run completed the concurrent workload and uploaded artifact `openssh-sftp-storage-comparison-41` (artifact ID `16955211426`).

All 80 fresh-session downloads, 20 persistent-session batch downloads and 60 concurrent downloads passed SHA-256 verification. The 360 write-diagnostic samples cover 3,869,614,080 uploaded bytes. SQLite used DELETE journal mode; `integrity_check` returned `ok`. No `SQLITE_BUSY`, `SQLITE_LOCKED`, database-locked, panic or ERROR strings appeared in the server logs.

### Repeatability result

Median aggregate throughput in MiB/s (run #40 versus repeat #41):

| Workers | Backend | #40 upload | #41 upload | #40 download | #41 download |
|---:|---|---:|---:|---:|---:|
| 1 | v-sftp / SQLite | 99.56 | 48.07 | 139.09 | 107.39 |
| 2 | v-sftp / SQLite | 110.78 | 51.15 | 177.50 | 130.94 |
| 4 | v-sftp / SQLite | 113.35 | 45.97 | 190.96 | 137.62 |
| 1 | OpenSSH / filesystem | 131.94 | 107.13 | 174.11 | 139.10 |
| 2 | OpenSSH / filesystem | 232.09 | 186.75 | 274.80 | 221.47 |
| 4 | OpenSSH / filesystem | 327.25 | 263.93 | 384.20 | 309.47 |

The repeat does **not** reproduce run #40's throughput. Both backends are slower in #41, indicating runner/workload-level variation, but the SQLite regression is substantially larger. The four-worker SQLite upload median fell from 113.35 to 45.97 MiB/s; its download median fell from 190.96 to 137.62 MiB/s. The fresh-session 32 MiB SQLite upload median was 44.44 MiB/s in #41, versus 96.51 MiB/s in #40. Persistent-session SQLite upload was 45.60 MiB/s versus 100.22 MiB/s in #40.

The diagnostic aggregates also moved adversely despite the same 4 MiB buffer: staging lease-fence time was 50.04 s versus 20.37 s in #40; staging upsert time was 15.70 s versus 10.01 s; staging commit time was 14.48 s versus 3.80 s; and total `WriteAt` duration was 82.77 s versus 35.82 s. These are summed per-writer phase durations, not wall-clock time. Lease-fence timing includes SQLite write-lock acquisition delay plus the fencing UPDATE; it is not a pure lock-wait measurement. For 32 MiB uploads, median accumulated fence time was 160.24 ms and median `WriteAt` duration was 497.57 ms.

The 4 MiB buffer did retain its mechanical effect: 900 staging flushes across the 360 diagnostic uploads, compared with 3,690 for the 1 MiB baseline. That reduction has not translated into repeatable throughput improvement. Because OpenSSH also slowed between #40 and #41, these two runs do not isolate the cause of the regression; they do, however, invalidate any claim that the 4 MiB result is a stable performance gain.

**Decision: retain the production 1 MiB buffer and DELETE journal mode. Do not promote the 4 MiB experiment or start a 2 MiB tuning experiment on this evidence.** The next performance investigation should target the SQLite writer/fencing/commit path under concurrent uploads, with measurements designed to separate lock acquisition, SQL execution and commit latency. Keep the current production defaults until a controlled change demonstrates repeatable gains without regressions.

Core CI [#968](https://github.com/zharia/v-sftp/actions/runs/49699855453) passed tests, vet and compilation for the benchmark documentation update. Earlier Core CI [#967](https://github.com/zharia/v-sftp/actions/runs/49699847717) was cancelled and superseded by #968.


## SQLite lock and connection-pool investigation — run #44

Run [#44](https://github.com/zharia/v-sftp/actions/runs/49709370696), commit `a829dc23b37538c7ffd70807ed8d6aaffc9748dc`, completed successfully on `workstream/admin-tui`. This was a diagnostic-only run: v-sftp was launched under `strace -f -ttT -yy` to observe SQLite file-lock, sleep, sync and file-I/O syscalls. It also recorded Go `database/sql.DB.Stats()` when each upload writer closed. **Do not compare this traced run's throughput or phase timings with untraced runs #38–#41**; syscall tracing materially perturbs this workload.

All 80 fresh-session downloads, 20 persistent-session batch downloads and 60 concurrent downloads passed SHA-256 verification. The 360 write-diagnostic records cover 3,869,614,080 uploaded bytes. SQLite used DELETE journal mode and `PRAGMA integrity_check` returned `ok`. No `SQLITE_BUSY`, `SQLITE_LOCKED`, `database is locked`, panic or `ERROR` strings appeared in the v-sftp stdout log.

### Connection-pool result

The pool counters are cumulative Go `database/sql` statistics sampled at writer close. Across all 360 samples:

| Metric | Observed |
|---|---:|
| Pool wait count | **0** |
| Pool wait duration | **0 ms** |
| Maximum open connections observed | 4 |
| Maximum in-use connections observed | 3 |
| Configured maximum open connections | 0 (unlimited) |

Every writer-close sample reported zero pool waits and zero accumulated pool-wait duration. The pool opened at most four connections during this workload. This rules out `database/sql` connection-pool queuing as the explanation for the measured upload delays in this run. It does not rule out SQLite's own single-writer serialization or time spent executing the lease-fencing UPDATE.

### Syscall observations

The corrected parser processed 4,426,515 completed selected-syscall records from the trace:

| Syscall | Calls | Accumulated duration |
|---|---:|---:|
| `fcntl` | 57,301 | 570.921 ms |
| `fsync` | 13,112 | 2.379 s |
| `nanosleep` | 143,789 | 13.197 s |
| `pread64` | 2,238,585 | 19.551 s |
| `pwrite64` | 1,973,728 | 22.614 s |

The raw trace contains 47,271 completed SQLite `F_SETLK` operations; no `EAGAIN` or `EACCES` file-lock failures were found. The trace also contains unfinished/resumed syscall records, so the parser's completed-call totals are not a count of every syscall entry. The sleep calls should not be attributed to SQLite's busy handler without stronger correlation: their requested intervals are commonly only tens of microseconds, and no failed SQLite file-lock attempts were observed.

These observations do not establish that SQLite lock acquisition is free of all contention. They do weaken the specific hypothesis that repeated failed POSIX file-lock attempts and busy-handler retries explain the long fence measurements. `fsync` accumulated time is also far smaller than the aggregate transaction-commit timing recorded by the application, so raw sync syscall duration alone does not explain commit latency.

### Write-path measurements and interpretation

Across the 360 uploads, accumulated per-writer phase durations were:

| Phase | Sum across uploads |
|---|---:|
| Staging lease-fence phase | 97.139 s |
| Staging upsert execution phase | 21.549 s |
| Staging transaction commits | 40.298 s |
| Final publication lease-fence phase | 16.496 s |
| Final publication SQL phase | 86.195 s |
| Final publication commits | 5.185 s |
| `WriteAt` duration | 161.067 s |

These are sums of per-upload durations, not wall-clock elapsed time. The staging fence phase times the first lease-fencing UPDATE inside the transaction; it includes SQLite lock acquisition and UPDATE execution, not a pure lock-wait measurement. The final publication SQL phase similarly includes the application SQL work measured before commit. Because this run was traced, these absolute timings are diagnostic clues only and are not suitable for comparison with untraced baseline timings.

**Conclusion:** connection-pool waiting was not observed in this traced workload. The trace found no failed SQLite POSIX lock attempts, but tracer-induced scheduling changes mean this does not rule out lock contention in ordinary execution. The remaining likely area is the SQLite write transaction itself: the lease-fencing UPDATE, staging upsert work, and transaction commit path under concurrent writers. Do not change pool limits, journal mode, durability settings or the production 1 MiB staging buffer on this evidence.

### Next investigation

Instrument the transaction boundary more finely without `strace`:

1. Separate time to acquire a dedicated SQL connection from transaction begin, and retain the pool counters as a control.
2. Measure the first write/lease-fence UPDATE separately from its `RowsAffected` check and subsequent staging upsert execution.
3. Record commit latency independently and correlate each phase with concurrent active writers.
4. Keep the production DELETE journal mode and 1 MiB buffer unchanged; compare any proposed transaction design against the same untraced workload with repeated runs.

The next experiment should test a narrowly scoped transaction/write-path hypothesis, not another buffer-size or journal-mode permutation.


## Untraced Go CPU profile — run #49

Run [#49](https://github.com/zharia/v-sftp/actions/runs/49768222394), commit `077a493d420b4d43cc90efe3704e3675519a7ed0`, completed successfully on 2026-12-16. This run captured a Go CPU profile during the ordinary, untraced SFTP benchmark and explicitly stopped v-sftp with SIGTERM before copying the profile into the artifact. The profile is valid (123 KiB; 116.34 s capture duration; 73.49 s of sampled CPU time). This corrects the earlier run #47 artifact, whose profile was zero bytes because the server was terminated only after artifact staging.

All 80 fresh-session downloads, 20 persistent-session batch downloads and 60 concurrent downloads passed SHA-256 verification. The 360 write-diagnostic samples cover 3,869,614,080 uploaded bytes. SQLite used DELETE journal mode; `PRAGMA integrity_check` returned `ok`. No SQLite busy/locked errors, database-locked messages, panics or application ERROR records were found in the server logs. The run's untraced throughput medians were:

| Concurrent workers | Backend | Upload MiB/s | Download MiB/s |
|---:|---|---:|---:|
| 1 | v-sftp / SQLite | 101.17 | 140.39 |
| 1 | OpenSSH / filesystem | 132.70 | 176.00 |
| 2 | v-sftp / SQLite | 104.18 | 181.72 |
| 2 | OpenSSH / filesystem | 231.83 | 269.54 |
| 4 | v-sftp / SQLite | 119.25 | 203.09 |
| 4 | OpenSSH / filesystem | 327.19 | 385.84 |

### CPU profile observations

The profile's largest flat sample buckets were:

| Function | Flat samples | Share of sampled CPU |
|---|---:|---:|
| `internal/runtime/syscall.Syscall6` | 18.18 s | 24.74% |
| `golang.org/x/crypto/chacha20.quarterRound` | 11.86 s | 16.14% |
| `modernc.org/libc.Xmemcpy` | 4.42 s | 6.01% |
| `runtime.memmove` | 3.34 s | 4.54% |
| `golang.org/x/crypto/internal/poly1305.update` | 2.70 s | 3.67% |
| `modernc.org/sqlite/lib._sqlite3VdbeExec` | 0.39 s flat; 23.22 s cumulative | 0.53% flat; 31.60% cumulative |

The cumulative stack view attributes 31.60% of sampled CPU to SQLite VDBE execution, 21.57% to `dbBlobReaderAt.ReadAt`, and 17.74% to `dbWriter.flushStagedLocked`. These stack totals overlap and must not be added together. SQLite B-tree page allocation accounts for 8.23% cumulative. The profile also exposes a material SSH transport cost: ChaCha20 stream encryption accounts for approximately 20.0% cumulative (including its quarter-round core), with Poly1305 authentication adding another visible flat cost. The negotiated cipher should be confirmed before treating this as a general property of all SSH sessions.

The 18.18 s `Syscall6` flat bucket is not a measurement of idle lock wait. Its sampled stacks include socket writes in SSH packet transmission, SQLite `pwrite` during commit, and memory mapping/unmapping in the modernc allocator. A CPU profile cannot distinguish storage-device latency or lock waiting from all time spent at a syscall boundary; use a separate low-overhead blocking/trace measurement if that distinction becomes necessary. In particular, the profile does not establish that SQLite lock contention is the root cause.

The profile supports two concrete avenues for the next investigation: reduce SQL/VDBE work and write amplification in the database-backed path, and quantify the SSH cipher cost separately from storage work. The current trace shows both read-side chunk retrieval and staged write/publication paths are significant. It does not by itself justify changing chunk size, journal mode, transaction boundaries, SSH cipher policy or the 1 MiB staging buffer. Keep DELETE mode and the 1 MiB production buffer unchanged pending a controlled change and repeated end-to-end evidence.

Artifact `openssh-sftp-storage-comparison-49` contains `v-sftp-cpu.pprof`, the raw benchmark samples, concurrency summary, storage footprint, write-path diagnostics and server logs. The profile can be inspected with `go tool pprof -top v-sftp-cpu.pprof`.
