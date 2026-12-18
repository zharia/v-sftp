# Health and liveness probes

v-sftp exposes an HTTP probe listener alongside the SSH/SFTP listener. It supports local supervision, container health checks, readiness decisions and a low-cardinality Prometheus metrics endpoint. It does not expose administrative data.

## Endpoints

| Endpoint | Meaning | Healthy response |
|---|---|---|
| `GET /livez` | Process liveness; does not depend on databases | HTTP 200, `{"status":"live"}` |
| `GET /readyz` or `GET /healthz` | Service readiness; checks startup completion, Couchbase Lite account-store connectivity and the CompactFS manager/root | HTTP 200, `{"status":"ready"}` |
| `GET /metrics` | Aggregate Prometheus text exposition for connections, authentication outcomes, SFTP bytes, active writers, publication latency/failures, storage capacity/inodes and storage/database errors | HTTP 200, Prometheus text format |

The probe endpoints also accept `HEAD`. `/metrics` accepts `GET` and `HEAD`; other methods return HTTP 405. Probe responses are JSON; metrics use Prometheus text format. All responses carry `Cache-Control: no-store`. Probe failure responses use HTTP 503 and do not disclose database errors, DSNs, paths or credentials.

**Liveness deliberately does not depend on storage.** Restarting a healthy process because the account database is briefly unavailable can amplify an outage. Use readiness to remove the instance from service while persistence is unavailable.

## Configuration

`HEALTH_ADDR` controls the probe listener. The default is `127.0.0.1:8081`, keeping it local to the host. Set it explicitly when a container orchestrator must reach the listener across its network namespace, and restrict access with deployment network policy. Do not expose the probe listener publicly.

```dotenv
LISTEN_ADDR=0.0.0.0:2022
HEALTH_ADDR=127.0.0.1:8081
STORAGE_DB_DIR=./data/storage
STORAGE_DB_NAME=v-sftp
```

## Probe examples

```sh
curl --fail http://127.0.0.1:8081/livez
curl --fail http://127.0.0.1:8081/readyz
curl --fail http://127.0.0.1:8081/healthz
curl --fail http://127.0.0.1:8081/metrics
```

For Kubernetes, set `HEALTH_ADDR=0.0.0.0:8081` and use separate liveness and readiness probes on port 8081.

## Semantics and limitations

- The listener starts after SSH bind, configuration validation, host-key loading and both persistence engines initialise.
- Readiness performs a bounded Couchbase Lite ping and checks the CompactFS storage root plus metadata roots for volumes already opened. Account volumes are opened lazily on first session and recovered before that account is served; readiness does not eagerly open every account volume or perform per-request integrity checks.
- A successful readiness response does not prove every account or filesystem operation is writable; CompactFS volume integrity, file durability and recovery correctness belong in acceptance tests.
- Liveness does not prove that an SSH client can authenticate or complete an SFTP transfer. Use protocol-level synthetic checks for that.
- `/metrics` uses fixed metric names and only fixed `store=account|filesystem` labels for capacity gauges; it has no user-controlled labels. It does not expose usernames, remote addresses, filenames, account IDs, paths, credentials or file contents. It reports process counters and aggregate storage capacity, not per-account telemetry.
- Keep the health/metrics listener private. The Kubernetes Service exposes only SFTP TCP 2022; do not publish port 8081 to untrusted networks. If Prometheus scrapes it, restrict the scrape path with network policy or host firewall.
