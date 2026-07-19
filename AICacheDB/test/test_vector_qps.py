#!/usr/bin/env python3
"""Long-lived RESP connection benchmark for AICacheDB VSET and VSEARCH."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import math
import os
import random
import socket
import statistics
import subprocess
import tempfile
import threading
import time


DIM = 512


def encode_resp(*parts):
    output = [f"*{len(parts)}\r\n".encode()]
    for part in parts:
        value = str(part).encode("utf-8")
        output.extend((f"${len(value)}\r\n".encode(), value, b"\r\n"))
    return b"".join(output)


class RespClient:
    def __init__(self, host, port):
        self.socket = socket.create_connection((host, port), timeout=10)
        self.file = self.socket.makefile("rb")

    def close(self):
        self.file.close()
        self.socket.close()

    def command(self, *parts):
        self.socket.sendall(encode_resp(*parts))
        return self._read()

    def _line(self):
        line = self.file.readline()
        if not line:
            raise EOFError("AICacheDB closed the connection")
        return line.rstrip(b"\r\n")

    def _read(self):
        line = self._line()
        prefix, body = line[:1], line[1:]
        if prefix == b"+":
            return body.decode()
        if prefix == b"-":
            raise RuntimeError(body.decode())
        if prefix == b":":
            return int(body)
        if prefix == b"$":
            size = int(body)
            if size < 0:
                return None
            value = self.file.read(size)
            self.file.read(2)
            return value.decode("utf-8")
        if prefix == b"*":
            return [self._read() for _ in range(int(body))]
        raise RuntimeError(f"unsupported RESP prefix {prefix!r}")


def make_vector(seed):
    randomizer = random.Random(seed)
    values = [randomizer.uniform(-1.0, 1.0) for _ in range(DIM)]
    norm = math.sqrt(sum(value * value for value in values))
    return ",".join(f"{value / norm:.6f}" for value in values)


def percentile(values, ratio):
    ordered = sorted(values)
    return ordered[min(len(ordered) - 1, int(len(ordered) * ratio))]


def run_benchmark(name, host, port, requests, concurrency, operation):
    counter = iter(range(requests))
    counter_lock = threading.Lock()

    def worker():
        client = RespClient(host, port)
        latencies = []
        completed = 0
        try:
            while True:
                with counter_lock:
                    try:
                        index = next(counter)
                    except StopIteration:
                        break
                started = time.perf_counter()
                operation(client, index)
                latencies.append((time.perf_counter() - started) * 1000.0)
                completed += 1
        finally:
            client.close()
        return completed, latencies

    started = time.perf_counter()
    with ThreadPoolExecutor(max_workers=concurrency) as executor:
        results = list(executor.map(lambda _: worker(), range(concurrency)))
    elapsed = time.perf_counter() - started
    latencies = [value for _, items in results for value in items]
    completed = sum(item[0] for item in results)
    return {
        "operation": name,
        "requests": completed,
        "concurrency": concurrency,
        "elapsed_seconds": round(elapsed, 3),
        "qps": round(completed / elapsed, 2),
        "latency_ms": {
            "mean": round(statistics.fmean(latencies), 3),
            "p50": round(percentile(latencies, 0.50), 3),
            "p95": round(percentile(latencies, 0.95), 3),
            "p99": round(percentile(latencies, 0.99), 3),
        },
    }


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8888)
    parser.add_argument("--seed-rows", type=int, default=1000)
    parser.add_argument("--requests", type=int, default=5000)
    parser.add_argument("--concurrency", type=int, default=8)
    parser.add_argument("--top-k", type=int, default=5)
    parser.add_argument("--threshold", type=float, default=0.80)
    parser.add_argument(
        "--server-bin",
        help="start an isolated AICacheDB instance from this binary before testing",
    )
    args = parser.parse_args()

    server = None
    workspace = None
    if args.server_bin:
        workspace = tempfile.TemporaryDirectory(prefix="aicachedb-qps-")
        os.makedirs(os.path.join(workspace.name, "Persistence"), exist_ok=True)
        config_path = os.path.join(workspace.name, "kvstore.conf")
        with open(config_path, "w", encoding="utf-8") as config:
            config.write(
                f"bind {args.host}\n"
                f"port {args.port}\n"
                "appendonly no\n"
                "appendfsync no\n"
            )
        server = subprocess.Popen(
            [os.path.abspath(args.server_bin), "-c", config_path],
            cwd=workspace.name,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        deadline = time.time() + 10
        while True:
            try:
                probe = RespClient(args.host, args.port)
                probe.close()
                break
            except OSError:
                if server.poll() is not None:
                    raise RuntimeError("AICacheDB exited before accepting connections")
                if time.time() >= deadline:
                    raise TimeoutError("AICacheDB did not start within 10 seconds")
                time.sleep(0.05)

    try:
        vectors = [make_vector(index) for index in range(max(128, args.seed_rows))]
        seed_client = RespClient(args.host, args.port)
        try:
            for index in range(args.seed_rows):
                result = seed_client.command(
                    "VSET", f"seed:{index}", f"answer:{index}", DIM, vectors[index]
                )
                if result != "OK":
                    raise RuntimeError(f"unexpected VSET response: {result!r}")
        finally:
            seed_client.close()

        vset = run_benchmark(
            "VSET", args.host, args.port, args.requests, args.concurrency,
            lambda client, index: client.command(
                "VSET", f"bench:{time.time_ns()}:{index}", f"answer:{index}",
                DIM, vectors[index % len(vectors)],
            ),
        )
        vsearch = run_benchmark(
            "VSEARCH", args.host, args.port, args.requests, args.concurrency,
            lambda client, index: client.command(
                "VSEARCH", DIM, vectors[index % len(vectors)], args.top_k, args.threshold
            ),
        )
        print(json.dumps({"seed_rows": args.seed_rows, "results": [vset, vsearch]}, indent=2))
    finally:
        if server is not None:
            server.terminate()
            try:
                server.wait(timeout=5)
            except subprocess.TimeoutExpired:
                server.kill()
                server.wait(timeout=5)
        if workspace is not None:
            workspace.cleanup()


if __name__ == "__main__":
    main()
