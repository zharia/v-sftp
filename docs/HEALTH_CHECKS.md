# Health and liveness probes

v-sftp exposes a small HTTP probe listener alongside the SSH/SFTP listener. It is intended for local service supervision, container health checks, and load-balancer readiness decisions; it does not expose metrics or administrative data.

## Endpoints

| Endpoint | Meaning | Healthy response |
|---|---|---|
| `GET /livez` | Process liveness. Answers whether the probe server is responsive. | HTTP 200, `{"status":"live"}` |
| `GET /readyz` or `GET /healthz` | Service readiness. Checks startup completion and the configured database, plus the filesystem storage root when filesystem storage is selected. | HTTP 200, `{"status":"ready"}` |

Both endpoints also accept `HEAD`. Other methods return HTTP 405. Responses are JSON and carry `Cache-Control: no-store`. Failure responses use HTTP 503 and do not disclose database errors, DSNs, paths, or credentials.

**Liveness deliberately does not depend on the database.** Restarting a healthy process because its database is briefly unavailable can amplify an outage. Use readiness to remove the instance from service while its dependency is unavailable.

## Configuration

`HEALTH_ADDR` controls the probe listener. The default is `127.0.0.1:8081`, which keeps it local to the host. Set it explicitly when a container orchestrator needs to reach the listener across its network namespace, and restrict access with the deployment network policy. Do not expose the probe listener publicly.

Example:

```dotenv
LISTEN_ADDR=0.0.0.0:2022
HEALTH_ADDR=127.0.0.1:8081
```

The supplied systemd unit binds the health listener to loopback.

## Probe examples

```sh
curl --fail http://127.0.0.1:8081/livez
curl --fail http://127.0.0.1:8081/readyz
# Equivalent compatibility endpoint:
curl --fail http://127.0.0.1:8081/healthz
```

For Kubernetes, set `HEALTH_ADDR=0.0.0.0:8081` so kubelet can reach the Pod listener (the default remains loopback for host deployments), then use separate probes:

```yaml
livenessProbe:
  httpGet:
    path: /livez
    port: 8081
  periodSeconds: 10
  timeoutSeconds: 2
  failureThreshold: 3

readinessProbe:
  httpGet:
    path: /readyz
    port: 8081
  periodSeconds: 5
  timeoutSeconds: 2
  failureThreshold: 2
```

For Docker or Podman, a health check can target readiness:

```dockerfile
HEALTHCHECK --interval=15s --timeout=3s --retries=3 \
  CMD curl --fail http://127.0.0.1:8081/readyz || exit 1
```

The image must contain `curl` for that example, or use an equivalent small HTTP probe utility.

## Semantics and limitations

- The listener is started only after the SSH listener has bound successfully and startup configuration, host-key loading, and database initialisation have completed.
- Readiness has a bounded two-second database check timeout.
- Filesystem mode additionally verifies that the configured base root remains present and is a directory.
- Database mode verifies database connectivity. It does not run a write transaction or prove that every table is writable on each probe; schema and storage correctness belong in startup migrations and acceptance tests.
- A successful liveness response does not prove that an SSH client can authenticate or complete an SFTP transfer. Use protocol-level synthetic checks for that.
- The probe server is not a metrics endpoint and does not reveal connection counts or user information.
