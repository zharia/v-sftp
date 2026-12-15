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

## Latest verified CI result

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
