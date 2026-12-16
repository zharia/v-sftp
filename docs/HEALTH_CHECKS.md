# Health and liveness probes

v-sftp exposes an HTTP probe listener alongside the SSH/SFTP listener. It supports local supervision, container health checks and readiness decisions; it does not expose metrics or administrative data.

## Endpoints

| Endpoint | Meaning | Healthy response |
|---|---|---|
| `GET /livez` | Process liveness; does not depend on databases | HTTP 200, `{"status":"live"}` |
| `GET /readyz` or `GET /healthz` | Service readiness; checks startup completion, SQL account database connectivity and Couchbase Lite filesystem engine connectivity | HTTP 200, `{"status":"ready"}` |

Both endpoints also accept `HEAD`. Other methods return HTTP 405. Responses are JSON and carry `Cache-Control: no-store`. Failure responses use HTTP 503 and do not disclose database errors, DSNs, paths or credentials.

**Liveness deliberately does not depend on storage.** Restarting a healthy process because a database is briefly unavailable can amplify an outage. Use readiness to remove the instance from service while either persistence dependency is unavailable.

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
```

For Kubernetes, set `HEALTH_ADDR=0.0.0.0:8081` and use separate liveness and readiness probes on port 8081.

## Semantics and limitations

- The listener starts after SSH bind, configuration validation, host-key loading and both persistence engines initialise.
- Readiness performs bounded connectivity checks against the SQL account database and Couchbase Lite filesystem engine.
- A successful readiness response does not prove every table or filesystem operation is writable; schema, blob durability and recovery correctness belong in startup checks and acceptance tests.
- Liveness does not prove that an SSH client can authenticate or complete an SFTP transfer. Use protocol-level synthetic checks for that.
- The probe server is not a metrics endpoint and does not reveal connection counts or user information.
