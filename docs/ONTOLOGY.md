# v-sftp domain ontology

The v-sftp ontology is the repository's formal, machine-readable description of the concepts and relationships that make up the service. It gives implementation, documentation, operations, integrations and future tooling a shared semantic vocabulary.

It is a **domain ontology**, not a claim that the software already emits RDF at runtime. It documents the current product model and constraints; it does not introduce a new persistence layer or alter SFTP wire behaviour.

## Deliverables

| Asset | Format | Purpose |
|---|---|---|
| [v-sftp.ttl](../ontology/v-sftp.ttl) | OWL 2 / RDF Turtle | Classes, properties, vocabulary, domain/range and axioms |
| [shapes.ttl](../ontology/shapes.ttl) | SHACL | Structural constraints for deployment and operational graphs |
| [minimal-deployment.ttl](../ontology/examples/minimal-deployment.ttl) | RDF Turtle | Small valid instance graph showing the supported architecture |
| [context.jsonld](../ontology/context.jsonld) | JSON-LD | Compact JSON-LD term context for integrations |
| [ontology.yml](../.github/workflows/ontology.yml) | GitHub Actions | Syntax and SHACL conformance validation |

Namespace: https://zharia.github.io/v-sftp/ontology#  
Ontology IRI: https://zharia.github.io/v-sftp/ontology  
Initial version: 1.0.0

## Conceptual model

1. **Service and identity** — a service owns accounts; an account has credentials, an account-scoped authorization policy, a virtual root and an isolated filesystem volume.
2. **Protocol and session** — an SFTP session runs over SSH transport, speaks SFTP and is bound to an account and the permission snapshot established at authentication.
3. **Persistence** — account store and filesystem engine are separate roles. Couchbase Lite C stores account/authentication records; CompactFS stores filesystem metadata and content.
4. **Filesystem and writes** — volumes contain directory entries; file objects may reference immutable chunks; writes are staged privately before publication.
5. **Ownership and exposure** — a single process owns writable state. A Linux FUSE mount is an alternative exposure path, not a concurrent writer beside the SFTP daemon.
6. **Durability and recovery** — sync makes staged state recoverable without publishing the replacement; successful close/release is the namespace publication boundary. Cold backup and restore are explicit provenance activities.

## Core invariants

- An account has one virtual root and one filesystem volume in the supported model.
- An account has one effective authorization policy; that policy grants one or more of read, list, write and delete.
- An SFTP session is associated with exactly one account, one policy snapshot, one SSH transport and the SFTP protocol.
- The account database and filesystem engine are distinct persistence roles. Couchbase Lite is not the filesystem data plane.
- Each writable volume has one exclusive process owner. Concurrent writable daemon/FUSE processes and shared writable replicas are unsupported.
- A staged write is not namespace-visible merely because it has been synchronised. Successful close/release publishes the completed replacement atomically.
- Backup is a cold, quiesced snapshot of account store, filesystem volumes and SSH host identity. Restore is explicit; the ontology does not imply off-host backup governance has been completed.
- Durability depends on the host filesystem and storage device honouring flush semantics. No unconditional hardware power-loss guarantee is represented.

OWL expresses vocabulary and broad semantic relationships. SHACL expresses validation constraints for concrete graphs. OWL uses an open-world assumption; it is not a closed-world database schema and does not itself enforce the cardinality constraints in shapes.ttl.

## Namespace and versioning

- Namespace IRI: https://zharia.github.io/v-sftp/ontology#
- Ontology IRI: https://zharia.github.io/v-sftp/ontology
- Version IRI: https://zharia.github.io/v-sftp/ontology/1.0.0
- Serialisation: RDF Turtle (UTF-8), with a JSON-LD context for application payloads.

Keep the namespace stable across compatible releases. Publish a new version IRI for breaking conceptual changes; preserve old version IRIs and document mappings rather than silently redefining terms. Additive terms and clarified labels may remain within a compatible version when their meaning does not change.

## Validation

The ontology workflow parses the OWL graph, SHACL shapes and example graph, then validates the example against the shapes. It fails on malformed RDF or a SHACL violation. The example is a structural conformance fixture, not a claim that a live service instance has been introspected.

Run locally:

    python -m pip install -r ontology/requirements.txt
    python scripts/validate-ontology.py

## Scope and extension rules

The ontology reflects the supported Linux amd64, single-process architecture. It does not model or promise multi-process shared writes, writable multi-replica storage, alternate runtime filesystem backends, an SFTP fsync extension that the server does not advertise, or hardware-independent power-loss guarantees.

When adding a product capability:
1. Define the concept and its operational meaning before adding implementation-specific names.
2. Add or refine OWL classes/properties with labels, comments, domains and ranges.
3. Add SHACL constraints only for invariants the supported product actually guarantees.
4. Extend the example graph and add positive/negative validation fixtures where useful.
5. Update this document, README and website together.
6. Keep the ontology version and changelog aligned with semantic compatibility.

The ontology is descriptive and normative only where an invariant is explicitly stated. It must not convert an unapproved deployment option into a supported feature.
