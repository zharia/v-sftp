# PostgreSQL overlay

This overlay selects PostgreSQL while retaining the persistent volume for the SSH host identity and the Couchbase Lite filesystem database. It does not install or manage PostgreSQL; provision a separately operated PostgreSQL service with TLS verification, backups, monitoring and a dedicated least-privilege database role.

Create a Kubernetes Secret named v-sftp-secrets containing DB_DSN. Do not commit credentials. The Secret's DB_DSN value takes precedence over the ConfigMap value.

Apply the overlay:

    kubectl apply -k deploy/kubernetes/overlays/postgresql

The base workload intentionally remains at one replica. Do not scale it horizontally until PostgreSQL multi-process lease/recovery acceptance is complete and a shared, durable SSH host-key strategy has been selected. A single ReadWriteOnce volume is not a shared multi-node storage design.
