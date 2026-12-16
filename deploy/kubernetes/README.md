# Kubernetes deployment

The supported starting point is a single-replica, non-root Deployment installed with Kustomize. It persists the Couchbase Lite filesystem database (including its blob store), the SQL account database and SSH host identity on one persistent volume. SFTP is exposed through a ClusterIP Service; the HTTP health listener remains internal to the Pod.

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

The ConfigMap configures SQLite at `/var/lib/v-sftp/sftp.db` for account/authentication records and Couchbase Lite at `/var/lib/v-sftp/storage` for filesystem documents and file blobs. Both, together with `/var/lib/v-sftp/host_key`, reside on the persistent volume. The Deployment uses `Recreate` and one replica; multiple processes must not share the database until cross-process writer fencing and recovery are proven.

The included Service is ClusterIP and does not expose SFTP publicly. Configure a LoadBalancer Service, TCP-capable ingress controller or controlled external TCP mapping for client access. The health port 8081 is not exposed by a Service.

## Live deployment acceptance

Repository CI includes a disposable kind cluster rehearsal in `.github/workflows/kubernetes-live-acceptance.yml`. It builds the production image, deploys the rendered base manifests to a disposable kind cluster, waits for PVC binding and readiness, checks the non-root runtime, provisions an SFTP account, writes a file, takes a cold backup with the Deployment scaled to zero, mutates the file, restores the PVC, and verifies that the original file, account and SSH host-key fingerprint return. This is a repeatable deployment and recovery acceptance test, not a substitute for testing the target cluster's CSI driver, storage class, ingress/TCP exposure, network policy, secrets integration, resource limits or failure domains.

Before production rollout, repeat the documented install on the target cluster and record its Kubernetes version, CSI/storage class, PVC binding and reclaim policy, node placement, network path, backup target, and restore result. Use an immutable image digest rather than `latest`.

## PostgreSQL accounts

The PostgreSQL overlay changes only the account/authentication database. Filesystem metadata and payloads remain in the Couchbase Lite database on the persistent volume. It does not install or manage PostgreSQL; provision a separately operated service with TLS verification, backups, monitoring and a least-privilege database role.

```sh
kubectl create secret generic v-sftp-secrets --from-literal=DB_DSN='postgres://USER:PASSWORD@HOST:5432/DB?sslmode=verify-full'
kubectl apply -k deploy/kubernetes/overlays/postgresql
```

Avoid shell history exposure when handling credentials; use an external secret manager where available.

## Probes and shutdown

- Startup and liveness use `/livez`, which does not depend on storage availability.
- Readiness uses `/readyz`, which checks both SQL account storage and Couchbase Lite filesystem storage.
- Kubelet probes use the Pod IP on port 8081; the ConfigMap sets `HEALTH_ADDR=0.0.0.0:8081`.
- SIGTERM/SIGINT marks the Pod unready and stops new SSH accepts. Existing sessions receive a bounded drain window; forced termination can still interrupt in-flight transfers.

## Security posture

- The container runs as UID/GID 10001, with a read-only root filesystem, no Linux capabilities, no privilege escalation and the RuntimeDefault seccomp profile.
- Only TCP 2022 is exposed through the included Service.
- Keep the health listener cluster-internal; do not publish port 8081.
- Keep PostgreSQL credentials in a Secret or external secret manager, never in a ConfigMap or Git.
- Persist and back up the Couchbase Lite database directory and the SSH host key.
- Apply NetworkPolicies to restrict inbound SFTP and outbound account-database traffic.
- Configure resource requests/limits and PVC storage class/size for the target environment.

## Explicit limitations

- This base is single-replica and single-process only. Do not increase replicas or run overlapping server processes against the same database.
- PostgreSQL for account records does not establish safe multi-instance filesystem access. Cross-process Couchbase Lite transaction, writer-lease, recovery and shared host-key coordination acceptance must pass first.
- Database FUSE is not enabled inside this container. A FUSE mount requires `/dev/fuse` and additional host/kernel permissions; do not add privileged mode or host-device access to the SFTP server Pod.
- Repository CI now deploys the base manifests and performs a cold PVC backup/restore on kind. This does not validate the target cluster's CSI driver, storage class, external SFTP exposure, network policies or operational backup target; complete those checks before production use.
