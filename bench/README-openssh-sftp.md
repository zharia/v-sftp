OpenSSH SFTP storage comparison

Compares v-sftp + SQLite with OpenSSH internal-sftp + ordinary filesystem files. Both are exercised by the same OpenSSH sftp client on the same Linux runner. Client buffer, outstanding request count, key type, payload, directions and repetitions are held constant; compression is disabled.

Workloads: 4 KiB, 1 MiB, 8 MiB and 32 MiB; three upload and three download samples per backend and size. Every download is SHA-256 verified. raw.csv contains individual samples and summary.json contains medians.

Timing includes a fresh SSH handshake, authentication, SFTP subsystem startup and transfer. This measures user-visible SFTP operations, not isolated storage API calls. Small-file measurements include proportionally more session overhead.

Both servers share the runner, kernel, local backing volume and page cache. This controls machine variance but does not model remote PostgreSQL, cold-cache operation or concurrent multi-client load. CI results are relative regression evidence, not production SLAs. Database allocated pages and filesystem allocated blocks are reported separately; they are not logical payload sizes.

The workflow runs on relevant changes to the benchmark/storage code on workstream/admin-tui, weekly, or by manual dispatch. It starts a real v-sftp daemon and an isolated OpenSSH internal-sftp server, provisions the same Ed25519 public key on both, then runs the OpenSSH client against each endpoint.
## Persistent-session mode

The same run also measures a sustained-transfer mode. For each backend and repetition, the client opens one SFTP session for the upload direction and one for the download direction. Each session transfers all four payload sizes (4 KiB, 1 MiB, 8 MiB and 32 MiB). The report records aggregate payload throughput and elapsed time per direction; it deliberately does not attribute a batch duration to individual files.

This mode amortises SSH negotiation and subsystem startup across four transfers. It complements, rather than replaces, the fresh-session results, which represent independent user-visible SFTP operations. The persistent-session samples and medians are in `summary.json` under `persistent_session_samples` and `persistent_session_summary`. All four downloaded files per session are SHA-256 verified.

Persistent-mode throughput is an aggregate across a mixed-size batch. It should not be compared directly with any single-file row in the fresh-session table.
