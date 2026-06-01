"""End-to-end integration test for engine_server.

Spins up the C++ engine_server binary, connects on the command port and the
event port, places a crossing pair of orders, and asserts that:
  1. The 'place' command response contains the expected trade.
  2. The same trade appears on the event port stream.
  3. The order book snapshot reflects remaining liquidity.

Run after building engine_server (e.g. `make engine` or the manual clang++
compile in the README).

Usage:
    python3 tests/test_e2e.py [--engine /path/to/engine_server]
"""
from __future__ import annotations

import argparse
import os
import shutil
import socket
import subprocess
import sys
import time

DEFAULT_BINARIES = [
    "engine/build/engine_server",
    "/tmp/engine_server",
]


def _find_binary(arg: str | None) -> str:
    if arg:
        return arg
    for p in DEFAULT_BINARIES:
        if os.path.isfile(p) and os.access(p, os.X_OK):
            return p
    raise SystemExit(
        "engine_server not found; build it first or pass --engine PATH "
        f"(checked: {DEFAULT_BINARIES})"
    )


def _wait_port(port: int, timeout: float = 5.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=0.5):
                return
        except OSError:
            time.sleep(0.05)
    raise TimeoutError(f"port {port} not ready within {timeout}s")


def _send(sock: socket.socket, line: str) -> list[str]:
    """Send one command, read until 'E' terminator."""
    sock.sendall(line.encode())
    buf = b""
    out: list[str] = []
    while True:
        chunk = sock.recv(4096)
        if not chunk:
            break
        buf += chunk
        while b"\n" in buf:
            line_b, buf = buf.split(b"\n", 1)
            s = line_b.decode()
            if s == "E":
                return out
            out.append(s)
    return out


def _readline(sock: socket.socket, deadline: float, buf: bytearray) -> str | None:
    sock.settimeout(max(0.05, deadline - time.time()))
    while b"\n" not in buf:
        try:
            chunk = sock.recv(4096)
        except socket.timeout:
            return None
        if not chunk:
            return None
        buf.extend(chunk)
        if time.time() > deadline:
            return None
    nl = buf.index(b"\n")
    line = bytes(buf[:nl]).decode()
    del buf[: nl + 1]
    return line


def main() -> int:
    p = argparse.ArgumentParser()
    p.add_argument("--engine", default=None)
    p.add_argument("--cmd-port", type=int, default=19001)
    p.add_argument("--evt-port", type=int, default=19002)
    args = p.parse_args()

    binary = _find_binary(args.engine)
    print(f"[test] using engine binary: {binary}")

    proc = subprocess.Popen(
        [binary, "--cmd-port", str(args.cmd_port), "--evt-port", str(args.evt_port)],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
    )
    try:
        _wait_port(args.cmd_port)
        _wait_port(args.evt_port)
        print("[test] engine_server is listening")

        evt = socket.create_connection(("127.0.0.1", args.evt_port))
        cmd = socket.create_connection(("127.0.0.1", args.cmd_port))

        # 1) Place resting sell.
        resp = _send(cmd, "P r1 BTC-USD S L 50000 5\n")
        assert resp and resp[0].startswith("R r1 OK"), f"unexpected: {resp}"
        print(f"[test] place sell -> {resp}")

        # 2) Place crossing buy → expect 1 trade in response.
        resp = _send(cmd, "P r2 BTC-USD B L 50000 3\n")
        assert resp and resp[0].startswith("R r2 OK"), f"unexpected: {resp}"
        trades = [l for l in resp if l.startswith("T ")]
        assert len(trades) == 1, f"expected 1 trade, got {trades}"
        f = trades[0].split()
        assert f[3] == "50000" and f[4] == "3", f"trade fields wrong: {f}"
        print(f"[test] crossing buy -> trade {trades[0]}")

        # 3) Same trade should appear on event port.
        buf = bytearray()
        deadline = time.time() + 3.0
        evt_line = None
        while time.time() < deadline:
            line = _readline(evt, deadline, buf)
            if line is None:
                break
            if line.startswith("T BTC-USD"):
                evt_line = line
                break
        assert evt_line, "no trade event received within 3s"
        ef = evt_line.split()
        assert ef[1] == "BTC-USD" and ef[5] == "3", f"event fields wrong: {ef}"
        print(f"[test] event stream    -> {evt_line}")

        # 4) Snapshot should show remaining 2 on the ask side.
        resp = _send(cmd, "S r3 BTC-USD 5\n")
        asks = [l for l in resp if l.startswith("A ")]
        bids = [l for l in resp if l.startswith("B ")]
        assert asks and asks[0].split()[2] == "2", f"unexpected asks: {asks}"
        assert not bids, f"expected no bids, got: {bids}"
        print(f"[test] snapshot        -> asks={asks} bids={bids}")

        print("\n[test] PASS")
        return 0
    except Exception as e:  # noqa: BLE001
        print(f"\n[test] FAIL: {e}", file=sys.stderr)
        return 1
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=2)
        except subprocess.TimeoutExpired:
            proc.kill()


if __name__ == "__main__":
    sys.exit(main())
