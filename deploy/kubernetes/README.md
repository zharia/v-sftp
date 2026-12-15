# Kubernetes deployment

The supported starting point is a single-replica, non-root Deployment installed with Kustomize. It uses a persistent volume for the SSH host key and application state, exposes SFTP through a ClusterIP Service, and keeps the HTTP health listener internal to the Pod for kubelet probes.

## Build and publish

Build locally:

    docker build -t v-sftp:local .

The container workflow is configured to publish multi-architecture images to GHCR from `main` and version tags. Before deployment, select an immutable image tag or digest in `base/deployment.yaml`; do not rely on `latest` for controlled rollouts. A successful build on a development branch does not publish an image. Verify that the intended package and immutable tag exist before deploying.

## Install

Review and adjust the PVC size and storage class in base/pvc.yaml, then:

    kubectl apply -k deploy/kubernetes/base
    kubectl -n default rollout status deployment/v-sftp
    kubectl -n default get pods,svc,pvc -l app.kubernetes.io/name=v-sftp

The default ConfigMap selects database storage backed by SQLite at /var/lib/v-sftp/sftp.db. The same persistent volume stores /var/lib/v-sftp/host_key, which preserves SSH server identity across Pod replacement. The Deployment uses Recreate and one replica to avoid overlapping writers to the same SQLite database and RWO volume.

The included Service is ClusterIP and does not expose SFTP publicly. Configure a LoadBalancer Service, a TCP-capable ingress controller, or a controlled external TCP mapping for client access. The health port 8081 is not exposed by a Service. The Service also exposes the read-only browser portal on cluster-internal port 8082. The Pod binds WEB_ADDR to 0.0.0.0:8082; expose it externally only through a TLS-terminating ingress or reverse proxy. Keep WEB_COOKIE_SECURE=true and do not publish the portal as plaintext HTTP.

### Private GHCR packages

If the GHCR package is private to the cluster, create a namespace-scoped pull secret and attach it to the Pod template (or configure it through your platform's workload policy):

```sh
kubectl create secret docker-registry ghcr-pull \
  --docker-server=ghcr.io \
  --docker-username=YOUR_GITHUB_USERNAME \
  --docker-password=YOUR_GITHUB_TOKEN
```

Grant the token only the package-read permission required to pull the image. Do not commit the token or the populated Secret to Git. For a public package, no image pull secret is required.

## PostgreSQL

For an independently managed PostgreSQL service:

1. Apply the PostgreSQL overlay.
2. Create Secret v-sftp-secrets with a TLS-verified DB_DSN.
3. Confirm PostgreSQL backup, restore, connection limits and network policy.
4. Keep one replica until multi-process lease fencing and host-key coordination have passed their acceptance gates.

    kubectl create secret generic v-sftp-secrets --from-literal=DB_DSN='postgres://USER:PASSWORD@HOST:5432/DB?sslmode=verify-full'
    kubectl apply -k deploy/kubernetes/overlays/postgresql

Avoid shell history exposure when handling credentials; use your cluster's external secret manager where available.

## Probes and shutdown

- Startup and liveness use /livez, which does not depend on database availability.
- Readiness uses /readyz, which checks startup and database connectivity (and the filesystem root in filesystem mode).
- Kubelet probes use the Pod IP on port 8081. The ConfigMap therefore sets HEALTH_ADDR=0.0.0.0:8081.
- SIGTERM/SIGINT marks the Pod unready and stops new SSH accepts. Existing sessions receive a 20-second drain window; remaining transports are then closed and handlers receive a further bounded cleanup interval. The Pod has a 30-second termination grace period. Forced termination can still interrupt in-flight transfers.

## Security posture

- The container runs as UID/GID 10001, with a read-only root filesystem, no Linux capabilities, no privilege escalation and the RuntimeDefault seccomp profile.
- TCP 2022 (SFTP) and TCP 8082 (read-only portal) are exposed through the included ClusterIP Service; neither is directly internet-facing.
- Keep the health listener cluster-internal; do not publish port 8081.
- Publish the portal only behind TLS termination; the portal cookie is Secure by default.
- Keep database credentials in a Secret or external secret manager, never in a ConfigMap or Git.
- Persist and back up the SSH host key. Replacing it changes the server identity and causes SSH host-key warnings for clients.
- Apply cluster NetworkPolicies to restrict inbound SFTP and outbound database traffic.
- Configure resource requests/limits and PVC storage class/size for the target environment.

## Explicit limitations

- This base is single-replica only. Do not increase replicas for SQLite or assume a shared RWO volume supports multi-node access.
- PostgreSQL alone does not establish safe multi-instance operation. The outstanding cross-process lease, reaper, crash-recovery and host-key coordination acceptance must pass first.
- Database FUSE is not enabled inside this container. A FUSE mount requires /dev/fuse and additional host/kernel permissions; do not add privileged mode or host-device access to the SFTP server Pod.
- Kubernetes manifests have not been validated against a live cluster merely by passing repository CI. Complete the cluster acceptance checklist before production use.
