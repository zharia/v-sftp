# Kubernetes deployment

The supported starting point is a single-replica, non-root Deployment installed with Kustomize. One persistent volume contains the Couchbase Lite account database, the complete CompactFS account-volume tree, and the SSH host identity. SFTP is exposed through a ClusterIP Service; the HTTP health listener remains internal to the Pod.

## Build and publish

Build locally:

```sh
docker build -t v-sftp:local .
```

The container workflow publishes multi-architecture images to GHCR on main and version tags. Select an immutable image tag or digest in `base/deployment.yaml`; do not rely on `latest` for controlled production rollouts. Verify the package exists before deploying.

## Install

Review PVC size and storage class in `base/pvc.yaml`, then:

```sh
kubectl apply -k deploy/kubernetes/base
kubectl -n default rollout status deployment/v-sftp
kubectl -n default get pods,svc,pvc -l app.kubernetes.io/name=v-sftp
```

The ConfigMap configures Couchbase Lite at `/var/lib/v-sftp/storage` for account and authentication records, and CompactFS at `/var/lib/v-sftp/filesystems` for filesystem namespace metadata, immutable objects and raw-writeback recovery state. It bounds retained account volumes to 32 and per-volume raw writeback cache to 4 MiB by default (128 MiB aggregate configured cache capacity), and applies SFTP umask `022` to new file/directory modes. Tune both only after measuring memory and file-descriptor headroom. The database, filesystem tree and `/var/lib/v-sftp/host_key` reside on the persistent volume. The Deployment uses `Recreate` and one replica; multiple processes must not share the database or account volumes until cross-process writer fencing and recovery are proven.

The included Service is ClusterIP and does not expose SFTP publicly. Configure a LoadBalancer Service, TCP-capable ingress controller or controlled external TCP mapping for client access. The health port 8081 is not exposed by a Service.

## Live deployment acceptance

Repository CI includes a disposable kind cluster rehearsal in `.github/workflows/kubernetes-live-acceptance.yml`. It builds the production image, deploys the rendered base manifests to a disposable kind cluster, waits for PVC binding and readiness, checks the non-root runtime, provisions an SFTP account, writes a file, takes a cold backup with the Deployment scaled to zero, mutates the file, restores the PVC, and verifies that the original file, account and SSH host-key fingerprint return. This is a repeatable deployment and recovery acceptance test, not a substitute for testing the target cluster's CSI driver, storage class, ingress/TCP exposure, network policy, secrets integration, resource limits or failure domains.

Before production rollout, repeat the documented install on the target cluster and record its Kubernetes version, CSI/storage class, PVC binding and reclaim policy, node placement, network path, backup target, and restore result. Use an immutable image digest rather than `latest`.

## Fresh account provisioning

Production deployment is a clean install: provision new accounts through the daemon-owned administration interface. Seeded development data is disposable; legacy account migration is not a production requirement.

## Probes and shutdown

- Startup and liveness use `/livez`, which does not depend on storage availability.
- Readiness uses `/readyz`, which checks the unified Couchbase Lite database.
- Kubelet probes use the Pod IP on port 8081; the ConfigMap sets `HEALTH_ADDR=0.0.0.0:8081`.
- SIGTERM/SIGINT marks the Pod unready and stops new SSH accepts. The server allows a 20-second graceful drain, closes remaining transports, then waits for handler exit before closing storage. The Deployment grants 45 seconds; clients should still retry interrupted transfers.

## Security posture

- The application container runs as UID/GID 10001, with a read-only root filesystem, no Linux capabilities, no privilege escalation and the RuntimeDefault seccomp profile. A narrowly scoped init container prepares the PVC: it rejects symlinked persistent storage subdirectories, assigns the data directories to UID/GID 10001, and enforces `0700` on the Couchbase Lite and CompactFS roots before the application starts. The init container needs root plus only `CHOWN`, `FOWNER` and `DAC_OVERRIDE` capabilities to normalise an existing PVC; the long-running SFTP container remains non-root and capability-free. This is required because the storage engines deliberately reject group/world-accessible data roots. Metadata limitations are documented: no chown, no special mode bits and no automatic atime updates.
- Only TCP 2022 is exposed through the included Service.
- Keep the health listener cluster-internal; do not publish port 8081.
- Persist and back up the Couchbase Lite database directory and the SSH host key.
- Apply NetworkPolicies to restrict inbound SFTP and outbound account-database traffic.
- Configure resource requests/limits and PVC storage class/size for the target environment.

## Explicit limitations

- This base is single-replica and single-process only. Do not increase replicas or run overlapping server processes against the same database or CompactFS account volumes. Standalone FUSE is an exclusive alternate owner and cannot run while the daemon is active.
- Database FUSE is not enabled inside this container. A FUSE mount requires `/dev/fuse` and additional host/kernel permissions; do not add privileged mode or host-device access to the SFTP server Pod.
- Repository CI now deploys the base manifests and performs a cold PVC backup/restore on kind. This does not validate the target cluster's CSI driver, storage class, external SFTP exposure, network policies or operational backup target; complete those checks before production use.
