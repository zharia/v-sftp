#!/usr/bin/env python3
"""Parse the v-sftp RDF assets and validate the reference graph with SHACL."""
from pathlib import Path
import sys
from rdflib import Graph
from pyshacl import validate

ROOT = Path(__file__).resolve().parents[1]
ONTOLOGY = ROOT / "ontology" / "v-sftp.ttl"
SHAPES = ROOT / "ontology" / "shapes.ttl"
EXAMPLE = ROOT / "ontology" / "examples" / "minimal-deployment.ttl"
NEGATIVE = ROOT / "ontology" / "negative-fixtures" / "missing-volume.ttl"

def parse(path: Path) -> Graph:
    graph = Graph()
    graph.parse(path, format="turtle")
    print(f"PARSE PASS  {path.relative_to(ROOT)} ({len(graph)} triples)")
    return graph

def main() -> int:
    ontology = parse(ONTOLOGY)
    shapes = parse(SHAPES)
    data = parse(EXAMPLE)
    conforms, report, report_text = validate(
        data_graph=data, shacl_graph=shapes, ont_graph=ontology,
        inference="rdfs", abort_on_first=False, allow_infos=False,
        allow_warnings=False, meta_shacl=True, advanced=True,
    )
    print(report_text)
    if not conforms:
        print("SHACL VALIDATION FAILED", file=sys.stderr)
        return 1
    print(f"SHACL PASS  {len(data)} data triples conform to the ontology constraints")
    negative = parse(NEGATIVE)
    invalid_data = data + negative
    invalid_conforms, _, invalid_report = validate(
        data_graph=invalid_data, shacl_graph=shapes, ont_graph=ontology,
        inference="rdfs", abort_on_first=False, allow_infos=False,
        allow_warnings=False, meta_shacl=True, advanced=True,
    )
    if invalid_conforms:
        print("SHACL NEGATIVE FIXTURE FAILED: invalid graph was accepted", file=sys.stderr)
        return 1
    if "hasVolume" not in invalid_report:
        print("SHACL NEGATIVE FIXTURE FAILED: expected missing-volume violation was not reported", file=sys.stderr)
        print(invalid_report, file=sys.stderr)
        return 1
    print("SHACL NEGATIVE PASS  missing-volume fixture rejected as expected")
    return 0

if __name__ == "__main__":
    raise SystemExit(main())
