## Current validated baseline — 18 December 2026

| Validation | Run | Result |
|---|---:|---|
| Core CI, race tests, vet and compile | [#50339307841](https://github.com/zharia/v-sftp/actions/runs/50339307841) | Passed |
| SFTP protocol, disk-capacity failure semantics and encrypted cold backup/restore | [#50339308121](https://github.com/zharia/v-sftp/actions/runs/50339308121) | Passed |
| OpenSSH interoperability | [#50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933) | Passed |
| Kernel-mounted FUSE lifecycle | [#50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865) | Passed on repository runner; writable FUSE approval separate |
| Storage benchmarks and 32-volume resource envelope | [#50341766531](https://github.com/zharia/v-sftp/actions/runs/50341766531) | Passed |
| Kubernetes schema/image validation | [#50346460471](https://github.com/zharia/v-sftp/actions/runs/50346460471) | Passed |
| Live kind PVC cold backup/restore | [#50346460467](https://github.com/zharia/v-sftp/actions/runs/50346460467) | Passed |
| Go vulnerability and dependency licence audit | [#50346460474](https://github.com/zharia/v-sftp/actions/runs/50346460474) | Passed |
| Non-root container persistent-state/log restart | [#50346524402](https://github.com/zharia/v-sftp/actions/runs/50346524402) | Passed |
| Debian package, systemd unit syntax and descriptor-limit validation | [#50340523262](https://github.com/zharia/v-sftp/actions/runs/50340523262) | Passed |

The CompactFS capacity artifact is [17247725477](https://github.com/zharia/v-sftp/actions/runs/50341766531/artifacts/17246840097). It records 32 account volumes, 15.1 MiB RSS growth, 8,265 total open descriptors, 354 total goroutines and the corresponding metadata/object/raw-writeback disk footprint. The daemon validates the calculated descriptor budget before listening; default configuration requires 9,024 descriptors and the packaged systemd unit sets `LimitNOFILE=65536`.

Two clean no-cache amd64 builds produced identical SHA-256 hashes for `v-sftp`, `v-sftp-migrate-accounts` and `v-sftp-migrate-filesystem` in Container #50346524402. The OCI image config/layer digests still differ because OS/package-manager layers are not byte-reproducible; no full OCI reproducibility claim is made. The age-encrypted backup acceptance verifies recipient enforcement, checksum verification, decryption and full restore. Disk-capacity regressions verify ENOSPC/EDQUOT propagation, preservation of the previously published file on failed staged uploads, and explicit ambiguous-commit handling when the metadata durability barrier fails after rename. Prometheus alert templates are provided at `deploy/monitoring/v-sftp-alerts.yaml`; active-writer pressure is a proxy, not a staged-byte growth metric.

The controlling engineering audit is [WORKSTREAM_AUDIT.md](WORKSTREAM_AUDIT.md). Production approval remains **NOT APPROVED** pending the external release-owner gates above. Preceding-release rollback rehearsal is a potential future feature only. Clean fresh provisioning is the supported path; all extant data is seeded development data, so production data migration is not required.
