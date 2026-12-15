#!/usr/bin/env python3
"""Compare SQLite-backed v-sftp with OpenSSH internal-sftp filesystem storage."""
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
repeats = int(os.environ.get("BENCH_REPEATS", "10"))
buf = int(os.environ.get("SFTP_BUFFER", str(256 * 1024)))
req = int(os.environ.get("SFTP_REQUESTS", "64"))
if repeats < 1 or buf < 1 or req < 1:
    raise ValueError("BENCH_REPEATS, SFTP_BUFFER and SFTP_REQUESTS must be positive")

sizes = [4096, 1048576, 8388608, 33554432]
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


def rate_statistics(values):
    """Return descriptive throughput statistics without hiding sample spread."""
    return {
        "median": statistics.median(values),
        "min": min(values),
        "max": max(values),
        "stdev": statistics.stdev(values) if len(values) > 1 else 0.0,
    }


def sftp(host, port, user, commands):
    with tempfile.NamedTemporaryFile("w", delete=False) as stream:
        stream.write("\n".join(commands) + "\n")
        batch = stream.name
    command = [
        "sftp", "-q", "-b", batch, "-P", str(port),
        "-B", str(buf), "-R", str(req), *ssh_options,
        f"{user}@{host}",
    ]
    started = time.perf_counter()
    try:
        result = subprocess.run(command, text=True, capture_output=True, timeout=600)
    finally:
        os.unlink(batch)
    elapsed = time.perf_counter() - started
    if result.returncode:
        raise RuntimeError(
            f"SFTP failed for {user}@{host}:{port} using {commands!r} "
            f"(exit {result.returncode}):\nstdout: {result.stdout}\nstderr: {result.stderr}"
        )
    return elapsed


def persistent_sftp(host, port, user, commands):
    """Run a batch of transfers over one SSH/SFTP session."""
    with tempfile.NamedTemporaryFile("w", delete=False) as stream:
        stream.write("\n".join(commands) + "\n")
        batch = stream.name
    command = [
        "sftp", "-q", "-b", batch, "-P", str(port),
        "-B", str(buf), "-R", str(req), *ssh_options,
        f"{user}@{host}",
    ]
    started = time.perf_counter()
    try:
        result = subprocess.run(command, text=True, capture_output=True, timeout=900)
    finally:
        os.unlink(batch)
    elapsed = time.perf_counter() - started
    if result.returncode:
        raise RuntimeError(f"Persistent SFTP failed for {user}@{host}:{port}: {result.stderr}")
    return elapsed


samples = []
summary = []
persistent_samples = []
persistent_summary = []
with tempfile.TemporaryDirectory() as temp_dir:
    root = pathlib.Path(temp_dir)
    for size in sizes:
        source = root / f"payload-{size}"
        block = hashlib.sha256(f"payload-{size}".encode()).digest()
        with source.open("wb") as stream:
            remaining = size
            while remaining:
                part = block[:min(remaining, len(block))]
                stream.write(part)
                remaining -= len(part)
        expected_hash = sha256(source)
        measurements = {target[0]: {"upload": [], "download": [], "upload_seconds": [], "download_seconds": []}
                        for target in targets}

        # Alternate which backend runs first on each paired repetition to
        # reduce systematic runner-load and cache-order bias.
        for iteration in range(1, repeats + 1):
            ordered_targets = targets if iteration % 2 else list(reversed(targets))
            for name, host, port, user in ordered_targets:
                remote = f"bench-{size}-{iteration}.bin"
                upload_time = sftp(host, port, user, [
                    f"put {shlex.quote(str(source))} {remote}"
                ])
                destination = root / f"download-{name}-{size}-{iteration}"
                download_time = sftp(host, port, user, [
                    f"get {remote} {shlex.quote(str(destination))}"
                ])
                if sha256(destination) != expected_hash:
                    raise RuntimeError(f"checksum mismatch: {name}, {size} bytes")
                destination.unlink()

                upload_rate = size / upload_time / 1048576
                download_rate = size / download_time / 1048576
                values = measurements[name]
                values["upload"].append(upload_rate)
                values["download"].append(download_rate)
                values["upload_seconds"].append(upload_time)
                values["download_seconds"].append(download_time)
                samples.append({
                    "backend": name,
                    "size_bytes": size,
                    "iteration": iteration,
                    "upload_seconds": round(upload_time, 6),
                    "upload_mib_s": round(upload_rate, 3),
                    "download_seconds": round(download_time, 6),
                    "download_mib_s": round(download_rate, 3),
                    "sha256_verified": True,
                    "buffer_bytes": buf,
                    "outstanding_requests": req,
                    "backend_order": "first" if ordered_targets[0][0] == name else "second",
                })

        for name, _, _, _ in targets:
            values = measurements[name]
            upload_median = statistics.median(values["upload"])
            download_median = statistics.median(values["download"])
            summary.append({
                "backend": name,
                "size_bytes": size,
                "repeats": repeats,
                "upload_median_seconds": statistics.median(values["upload_seconds"]),
                "upload_median_mib_s": upload_median,
                "download_median_seconds": statistics.median(values["download_seconds"]),
                "download_median_mib_s": download_median,
                "upload_mib_s_statistics": rate_statistics(values["upload"]),
                "download_mib_s_statistics": rate_statistics(values["download"]),
            })
            print(
                f"{name:20s} {size:>10,d} B "
                f"upload {upload_median:8.2f} MiB/s "
                f"download {download_median:8.2f} MiB/s",
                flush=True,
            )

    # Persistent mode amortises connection setup across all four file sizes.
    total_bytes = sum(sizes)
    for iteration in range(1, repeats + 1):
        ordered_targets = targets if iteration % 2 else list(reversed(targets))
        for name, host, port, user in ordered_targets:
            upload_commands = [
                "put " + shlex.quote(str(root / ("payload-" + str(size)))) + " persistent-" + str(size) + "-" + str(iteration) + ".bin"
                for size in sizes
            ]
            upload_time = persistent_sftp(host, port, user, upload_commands)
            download_commands = [
                "get persistent-" + str(size) + "-" + str(iteration) + ".bin " + shlex.quote(str(root / ("persistent-" + name + "-" + str(size) + "-" + str(iteration))))
                for size in sizes
            ]
            download_time = persistent_sftp(host, port, user, download_commands)
            for size in sizes:
                destination = root / ("persistent-" + name + "-" + str(size) + "-" + str(iteration))
                if sha256(destination) != sha256(root / ("payload-" + str(size))):
                    raise RuntimeError("persistent-session checksum mismatch: " + name + ", " + str(size))
                destination.unlink()
            persistent_samples.append({
                "backend": name, "iteration": iteration, "payload_bytes": total_bytes,
                "upload_seconds": round(upload_time, 6),
                "upload_mib_s": round(total_bytes / upload_time / 1048576, 3),
                "download_seconds": round(download_time, 6),
                "download_mib_s": round(total_bytes / download_time / 1048576, 3),
                "files_per_session": len(sizes), "sha256_verified": True,
                "backend_order": "first" if ordered_targets[0][0] == name else "second",
            })

    for name, _, _, _ in targets:
        rows = [row for row in persistent_samples if row["backend"] == name]
        persistent_summary.append({
            "backend": name, "repeats": len(rows), "files_per_session": len(sizes),
            "payload_bytes_per_direction": total_bytes,
            "upload_median_seconds": statistics.median(row["upload_seconds"] for row in rows),
            "upload_median_mib_s": statistics.median(row["upload_mib_s"] for row in rows),
            "download_median_seconds": statistics.median(row["download_seconds"] for row in rows),
            "download_median_mib_s": statistics.median(row["download_mib_s"] for row in rows),
            "upload_mib_s_statistics": rate_statistics([row["upload_mib_s"] for row in rows]),
            "download_mib_s_statistics": rate_statistics([row["download_mib_s"] for row in rows]),
        })

with (out / "raw.csv").open("w", newline="") as stream:
    writer = csv.DictWriter(stream, fieldnames=list(samples[0]))
    writer.writeheader()
    writer.writerows(samples)

report = {
    "method": "OpenSSH sftp client; v-sftp SQLite vs OpenSSH internal-sftp filesystem",
    "client": {
        "buffer_bytes": buf,
        "outstanding_requests": req,
        "compression": False,
    },
    "repeats": repeats,
    "backend_order": "alternated per paired repetition to reduce order bias",
    "summaries": summary,
    "persistent_session_samples": persistent_samples,
    "persistent_session_summary": persistent_summary,
    "notes": [
        "Fresh SSH/SFTP session per transfer; timings include handshake and subsystem startup.",
        "Persistent mode transfers all four sizes per direction over one session; throughput is aggregate, not per-file.",
        "Both servers share runner, kernel, backing volume and page cache.",
        "v-sftp stores metadata and 32 KiB chunks in SQLite; OpenSSH writes ordinary files.",
        "All downloaded payloads are SHA-256 verified.",
        "CI measurements are comparative, not production SLAs.",
    ],
}
with (out / "summary.json").open("w") as stream:
    json.dump(report, stream, indent=2)
print(f"Reports: {out}/raw.csv and {out}/summary.json")
