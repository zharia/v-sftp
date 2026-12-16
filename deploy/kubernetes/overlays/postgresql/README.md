# PostgreSQL overlay

This overlay selects PostgreSQL for account and authentication records while retaining the persistent volume for the SSH host identity and the Couchbase Lite filesystem database. It does not install or manage PostgreSQL; provision a separately operated PostgreSQL service with TLS verification, backups, monitoring and a dedicated least-privilege database role.

Create a Kubernetes Secret named `v-sftp-secrets` containing `DB_DSN`. The PostgreSQL overlay deliberately does not place a database connection string in its ConfigMap. Do not commit credentials.

Apply the overlay:

    kubectl apply -k deploy/kubernetes/overlays/postgresql

The base workload intentionally remains at one replica. Couchbase Lite's database directory is protected by a process lock, and concurrent server processes sharing that directory are unsupported. Do not scale the deployment horizontally. A single ReadWriteOnce volume is not a shared multi-node storage design.
