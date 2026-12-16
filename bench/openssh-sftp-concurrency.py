#!/usr/bin/env python3
"""Concurrent OpenSSH SFTP workload comparison for SQLite and filesystem servers."""
import concurrent.futures
import csv
import hashlib
import json
import os
import pathlib
import shlex
import statistics
import subprocess
import tempfile
import time

key = os.environ["BENCH_SSH_KEY"]
out = pathlib.Path(os.environ.get("BENCH_RESULTS", "sftp-storage-comparison"))
out.mkdir(parents=True, exist_ok=True)
repeats = int(os.environ.get("CONCURRENCY_REPEATS", "10"))
levels = [int(value) for value in os.environ.get("SFTP_CONCURRENCY_LEVELS", "1,2,4").split(",")]
buf = int(os.environ.get("SFTP_BUFFER", "32768"))
req = int(os.environ.get("SFTP_REQUESTS", "64"))
if repeats < 1 or not levels or any(level < 1 for level in levels) or buf < 1 or req < 1:
    raise ValueError("repetitions, concurrency levels, buffer and request count must be positive")
if len(set(levels)) != len(levels):
    raise ValueError("concurrency levels must be unique")

sizes = [4096, 1048576, 8388608, 33554432]
total_bytes = sum(sizes)
targets = [
    ("v-sftp-sqlite", "127.0.0.1", 2022, "bench"),
    ("openssh-filesystem", "127.0.0.1", 2222, "sftpbench"),
]
ssh_options = [
    "-i", key, "-oBatchMode=yes", "-oIdentitiesOnly=yes",
    "-oStrictHostKeyChecking=no", "-oUserKnownHostsFile=/dev/null",
    "-oLogLevel=ERROR", "-oCompression=no",
]


def sha256(path):
    digest = hashlib.sha256()
    with open(path, "rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def run_batch(host, port, user, commands):
    with tempfile.NamedTemporaryFile("w", delete=False) as stream:
        stream.write("\n".join(commands) + "\n")
        batch = stream.name
    command = [
        "sftp", "-q", "-b", batch, "-P", str(port),
        "-B", str(buf), "-R", str(req), *ssh_options, f"{user}@{host}",
    ]
    started = time.perf_counter()
    try:
        result = subprocess.run(command, text=True, capture_output=True, timeout=900)
    finally:
        os.unlink(batch)
    elapsed = time.perf_counter() - started
    if result.returncode:
        raise RuntimeError(
            f"Concurrent SFTP failed for {user}@{host}:{port}, commands={commands!r}, "
            f"exit={result.returncode}, stdout={result.stdout}, stderr={result.stderr}"
        )
    return elapsed


def distribution(values):
    ordered = sorted(values)
    def percentile(fraction):
        index = max(0, min(len(ordered) - 1, int((len(ordered) - 1) * fraction + 0.5)))
        return ordered[index]
    return {
        "min": min(ordered),
        "p50": statistics.median(ordered),
        "p95": percentile(0.95),
        "max": max(ordered),
        "stdev": statistics.stdev(ordered) if len(ordered) > 1 else 0.0,
    }


samples = []
with tempfile.TemporaryDirectory() as temp_dir:
    root = pathlib.Path(temp_dir)
    payloads = {}
    hashes = {}
    for size in sizes:
        source = root / f"payload-{size}"
        block = hashlib.sha256(f"concurrent-payload-{size}".encode()).digest()
        with source.open("wb") as stream:
            remaining = size
            while remaining:
                part = block[:min(remaining, len(block))]
                stream.write(part)
                remaining -= len(part)
        payloads[size] = source
        hashes[size] = sha256(source)

    for level in levels:
        for iteration in range(1, repeats + 1):
            ordered_targets = targets if iteration % 2 else list(reversed(targets))
            for name, host, port, user in ordered_targets:
                remote_by_worker = {
                    worker: [f"conc-{level}-{iteration}-{worker}-{size}.bin" for size in sizes]
                    for worker in range(level)
                }
                upload_commands = {
                    worker: [
                        f"put {shlex.quote(str(payloads[size]))} {remote_by_worker[worker][index]}"
                        for index, size in enumerate(sizes)
                    ]
                    for worker in range(level)
                }
                upload_started = time.perf_counter()
                with concurrent.futures.ThreadPoolExecutor(max_workers=level) as pool:
                    upload_durations = list(pool.map(
                        lambda worker: run_batch(host, port, user, upload_commands[worker]),
                        range(level),
                    ))
                upload_wall = time.perf_counter() - upload_started

                destinations = {
                    (worker, size): root / f"download-{name}-{level}-{iteration}-{worker}-{size}"
                    for worker in range(level) for size in sizes
                }
                download_commands = {
                    worker: [
                        f"get {remote_by_worker[worker][index]} {shlex.quote(str(destinations[(worker, size)]))}"
                        for index, size in enumerate(sizes)
                    ]
                    for worker in range(level)
                }
                download_started = time.perf_counter()
                with concurrent.futures.ThreadPoolExecutor(max_workers=level) as pool:
                    download_durations = list(pool.map(
                        lambda worker: run_batch(host, port, user, download_commands[worker]),
                        range(level),
                    ))
                download_wall = time.perf_counter() - download_started

                for worker in range(level):
                    for size in sizes:
                        destination = destinations[(worker, size)]
                        if sha256(destination) != hashes[size]:
                            raise RuntimeError(
                                f"Concurrent checksum mismatch: {name}, concurrency={level}, "
                                f"iteration={iteration}, worker={worker}, size={size}"
                            )
                        destination.unlink()

                sample = {
                    "backend": name,
                    "concurrency": level,
                    "iteration": iteration,
                    "workers": level,
                    "files_per_worker_per_direction": len(sizes),
                    "payload_bytes_per_worker_per_direction": total_bytes,
                    "upload_wall_seconds": round(upload_wall, 6),
                    "upload_aggregate_mib_s": round(level * total_bytes / upload_wall / 1048576, 3),
                    "upload_worker_seconds": [round(value, 6) for value in upload_durations],
                    "download_wall_seconds": round(download_wall, 6),
                    "download_aggregate_mib_s": round(level * total_bytes / download_wall / 1048576, 3),
                    "download_worker_seconds": [round(value, 6) for value in download_durations],
                    "sha256_verified": True,
                    "backend_order": "first" if ordered_targets[0][0] == name else "second",
                }
                samples.append(sample)
                print(
                    f"{name} concurrency={level} iteration={iteration} "
                    f"upload={sample['upload_aggregate_mib_s']:.2f} MiB/s "
                    f"download={sample['download_aggregate_mib_s']:.2f} MiB/s",
                    flush=True,
                )

summary = []
for level in levels:
    for name, _, _, _ in targets:
        rows = [row for row in samples if row["concurrency"] == level and row["backend"] == name]
        summary.append({
            "backend": name,
            "concurrency": level,
            "repeats": len(rows),
            "workers": level,
            "payload_bytes_per_worker_per_direction": total_bytes,
            "upload_aggregate_mib_s": distribution([row["upload_aggregate_mib_s"] for row in rows]),
            "download_aggregate_mib_s": distribution([row["download_aggregate_mib_s"] for row in rows]),
            "upload_wall_seconds": distribution([row["upload_wall_seconds"] for row in rows]),
            "download_wall_seconds": distribution([row["download_wall_seconds"] for row in rows]),
        })

with (out / "concurrency-raw.csv").open("w", newline="") as stream:
    writer = csv.DictWriter(stream, fieldnames=list(samples[0]))
    writer.writeheader()
    writer.writerows(samples)
report = {
    "method": "Concurrent OpenSSH sftp clients; SQLite-backed v-sftp vs OpenSSH internal-sftp filesystem",
    "repeats": repeats,
    "concurrency_levels": levels,
    "client": {"buffer_bytes": buf, "outstanding_requests": req, "compression": False},
    "payload_sizes_bytes": sizes,
    "payload_bytes_per_worker_per_direction": total_bytes,
    "backend_order": "alternated per paired repetition",
    "sqlite_journal_mode": os.environ.get("SQLITE_JOURNAL_MODE", "DELETE (SQLite default)"),
    "samples": samples,
    "summary": summary,
    "notes": [
        "Each worker uses one persistent SFTP session for upload and one for download, transferring all four file sizes in each direction.",
        "All workers upload concurrently in one phase, then download concurrently in a second phase.",
        "Aggregate throughput is total bytes across workers divided by phase wall time.",
        "Worker session durations are retained separately; p50/p95 refer to repeated aggregate samples, not individual SFTP request latency.",
        "Every downloaded file is SHA-256 verified.",
        "Both servers share the runner, kernel, backing volume and page cache; results are comparative CI evidence, not production SLAs.",
    ],
}
(out / "concurrency-summary.json").write_text(json.dumps(report, indent=2) + "\n")
print(f"Concurrency reports: {out}/concurrency-raw.csv and {out}/concurrency-summary.json")
