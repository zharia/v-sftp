OpenSSH SFTP storage comparison

Compares v-sftp + SQLite with OpenSSH internal-sftp + ordinary filesystem files. Both are exercised by the same OpenSSH sftp client on the same Linux runner. Client buffer, outstanding request count, key type, payload, directions and repetitions are held constant; compression is disabled.

Workloads: 4 KiB, 1 MiB, 8 MiB and 32 MiB; ten upload and ten download samples per backend and size by default (configurable with BENCH_REPEATS). Every download is SHA-256 verified. raw.csv contains individual samples and summary.json contains medians.

Timing includes a fresh SSH handshake, authentication, SFTP subsystem startup and transfer. This measures user-visible SFTP operations, not isolated storage API calls. Small-file measurements include proportionally more session overhead.

Both servers share the runner, kernel, local backing volume and page cache. This controls machine variance but does not model remote PostgreSQL, cold-cache operation or concurrent multi-client load. CI results are relative regression evidence, not production SLAs. Database allocated pages and filesystem allocated blocks are reported separately; they are not logical payload sizes.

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

Run [#24](https://github.com/zharia/v-sftp/actions/runs/49665138553), commit `df5fb018e41400a3bd4a5379c6994e49e9100280`, completed successfully on 2026-12-15. The workflow confirms ten repetitions, alternates backend order per paired repetition, and completed all workload, storage-capture and artifact-upload steps. All 80 fresh-session downloads (4 sizes × 2 backends × 10 repetitions) and all 20 persistent-session batch downloads passed SHA-256 verification.

### Fresh session per transfer

Median throughput in MiB/s, with observed minimum–maximum across ten samples:

| Payload | Backend | Upload median (range) | Download median (range) |
|---:|---|---:|---:|
| 4 KiB | v-sftp / SQLite | 0.042 (0.037–0.071) | 0.042 (0.041–0.042) |
| 4 KiB | OpenSSH / filesystem | 0.023 (0.022–0.023) | 0.023 (0.023–0.023) |
| 1 MiB | v-sftp / SQLite | 9.580 (9.433–15.538) | 9.836 (9.368–10.042) |
| 1 MiB | OpenSSH / filesystem | 5.730 (5.625–5.766) | 5.722 (5.695–5.756) |
| 8 MiB | v-sftp / SQLite | 51.108 (45.781–66.320) | 58.822 (58.239–59.578) |
| 8 MiB | OpenSSH / filesystem | 30.317 (30.093–42.927) | 43.471 (42.386–43.648) |
| 32 MiB | v-sftp / SQLite | 94.974 (92.336–112.608) | 129.685 (124.389–156.443) |
| 32 MiB | OpenSSH / filesystem | 106.937 (103.739–108.256) | 147.544 (135.597–149.166) |

Interpretation: v-sftp/SQLite has the higher median at 1 MiB and 8 MiB in both directions. OpenSSH is faster at 4 KiB and 32 MiB. At 32 MiB, OpenSSH leads by about 12.6% on upload and 13.8% on download. At 8 MiB, v-sftp leads by about 68.6% on upload and 35.3% on download. These are measurements of the complete fresh SSH/SFTP operation, not isolated storage-engine throughput.

The spread matters: v-sftp's 1 MiB upload and 8 MiB upload distributions contain notably faster samples than their medians, while OpenSSH's 8 MiB upload has two slower samples. Treat the medians as the central comparison, not as deterministic rates. The raw CSV preserves every sample and alternating backend order for independent analysis.

### Persistent SFTP session

Each sample transfers a mixed batch of 4 KiB + 1 MiB + 8 MiB + 32 MiB (42,995,712 bytes) over one upload session and one download session. Median aggregate throughput, with observed minimum–maximum across ten samples:

| Backend | Upload median (range) | Download median (range) |
|---|---:|---:|
| v-sftp / SQLite | 103.177 MiB/s (97.445–111.620) | 137.630 MiB/s (133.421–139.254) |
| OpenSSH / filesystem | 131.478 MiB/s (125.215–134.124) | 171.141 MiB/s (159.410–179.287) |

OpenSSH leads persistent aggregate throughput by approximately 27.4% on upload and 24.3% on download. The batch contains four files and amortises connection setup; do not compare its aggregate rate with a single-file row above.

### Storage footprint

Post-workload measurements:

| Measurement | SQLite | OpenSSH filesystem |
|---|---:|---:|
| Stored objects/files | 1 database | 80 files |
| Logical bytes | 908,574,720 | 859,914,240 |
| Allocated bytes | 908,578,816 | 859,914,240 |

SQLite page size was 4,096 bytes, with 221,820 total pages and 8,333 freelist pages (34,131,968 reusable bytes). Subtracting freelist pages leaves 874,442,752 bytes of non-freelist database pages, about 1.69% above the OpenSSH payload bytes. The physical SQLite file is about 5.66% larger than the OpenSSH payload, but that includes reusable freelist pages and database structure; it is not a like-for-like payload overhead measurement. SQLite `integrity_check` returned `ok`.

The workflow artifact `openssh-sftp-storage-comparison-24` contains `raw.csv`, `summary.json`, `storage-footprint.json` and server diagnostics. `summary.json` records ten fresh-session repetitions per backend/size and ten persistent-session repetitions per backend.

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
