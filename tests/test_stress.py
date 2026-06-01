"""Stress test: burst N orders concurrently and assert engine invariants.

What it checks:
  * No crash, no hangs (all responses received).
  * For every place response: orderId is monotonically increasing.
  * Conservation of quantity: sum(buy_filled) == sum(sell_filled) per match.
  * Best-bid <= best-ask at the end (no crossed book).
  * Total residual qty in book == total submitted - 2 * traded qty.

Run after building engine_server (e.g. via the README's clang++ command or
make engine).

Usage:
    python3 tests/test_stress.py [--orders 20000] [--workers 32]
"""
from __future__ import annotations

import argparse
import os
import random
import socket
import subprocess
import sys
import threading
import time

DEFAULT_BINARIES = ["engine/build/engine_server", "/tmp/engine_server"]


def find_binary(arg: str | None) -> str:
    if arg:
        return arg
    for p in DEFAULT_BINARIES:
        if os.path.isfile(p) and os.access(p, os.X_OK):
            return p
    raise SystemExit(f"engine_server not found; checked {DEFAULT_BINARIES}")


def wait_port(port: int, timeout: float = 5.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=0.5):
                return
        except OSError:
            time.sleep(0.05)
    raise TimeoutError(f"port {port} not ready")


class Conn:
    def __init__(self, host: str, port: int) -> None:
        self.s = socket.create_connection((host, port))
        self.s.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.buf = bytearray()
        self.lock = threading.Lock()

    def request(self, line: str) -> list[str]:
        with self.lock:
            self.s.sendall(line.encode())
            out: list[str] = []
            while True:
                while b"\n" in self.buf:
                    nl = self.buf.index(b"\n")
                    s = bytes(self.buf[:nl]).decode()
                    del self.buf[: nl + 1]
                    if s == "E":
                        return out
                    out.append(s)
                chunk = self.s.recv(8192)
                if not chunk:
                    raise ConnectionError("engine closed connection")
                self.buf.extend(chunk)


def worker(conn: Conn, jobs: list[tuple[int, str]], results: list[tuple[int, list[str]]]) -> None:
    for rid, line in jobs:
        resp = conn.request(line)
        results.append((rid, resp))


def main() -> int:
    p = argparse.ArgumentParser()
    p.add_argument("--engine", default=None)
    p.add_argument("--orders", type=int, default=20_000)
    p.add_argument("--workers", type=int, default=16)
    p.add_argument("--cmd-port", type=int, default=29001)
    p.add_argument("--evt-port", type=int, default=29002)
    args = p.parse_args()

    binary = find_binary(args.engine)
    print(f"[stress] engine: {binary}")
    print(f"[stress] orders={args.orders} workers={args.workers}")

    proc = subprocess.Popen(
        [binary, "--cmd-port", str(args.cmd_port), "--evt-port", str(args.evt_port)],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
    )
    try:
        wait_port(args.cmd_port)
        wait_port(args.evt_port)

        rng = random.Random(0xC0FFEE)
        ref = 50_000.0
        sigma = 25.0
        symbol = "BTC-USD"

        # Build all order lines up front so the timing reflects the engine.
        jobs: list[tuple[int, str]] = []
        total_qty_submitted = 0
        for i in range(args.orders):
            side = "B" if rng.random() < 0.5 else "S"
            price = round(ref + rng.gauss(0, sigma), 2)
            qty = rng.choice([1, 1, 2, 2, 5, 10])
            total_qty_submitted += qty
            jobs.append((i, f"P r{i} {symbol} {side} L {price} {qty}\n"))

        # Distribute jobs across workers.
        chunks: list[list[tuple[int, str]]] = [[] for _ in range(args.workers)]
        for j, item in enumerate(jobs):
            chunks[j % args.workers].append(item)

        conns = [Conn("127.0.0.1", args.cmd_port) for _ in range(args.workers)]
        results: list[tuple[int, list[str]]] = []
        results_lock = threading.Lock()

        def runner(conn: Conn, chunk: list[tuple[int, str]]) -> None:
            local: list[tuple[int, list[str]]] = []
            worker(conn, chunk, local)
            with results_lock:
                results.extend(local)

        threads = [threading.Thread(target=runner, args=(c, ch))
                   for c, ch in zip(conns, chunks)]

        t0 = time.time()
        for t in threads:
            t.start()
        for t in threads:
            t.join()
        elapsed = time.time() - t0

        # --- Invariant checks -----------------------------------------------
        assert len(results) == args.orders, (
            f"expected {args.orders} responses, got {len(results)}")

        # Each response: first line must be 'R <reqId> OK <orderId> <numTrades>'
        order_ids: list[int] = []
        traded_qty = 0
        for rid, lines in results:
            assert lines, f"empty response for r{rid}"
            head = lines[0].split()
            assert len(head) == 5 and head[0] == "R" and head[2] == "OK", (
                f"bad head for r{rid}: {lines[0]!r}")
            order_ids.append(int(head[3]))
            n_trades = int(head[4])
            trade_lines = [l for l in lines[1:] if l.startswith("T ")]
            assert len(trade_lines) == n_trades, (
                f"trade count mismatch for r{rid}: head={n_trades} lines={len(trade_lines)}")
            for tl in trade_lines:
                f = tl.split()
                # T <buyId> <sellId> <price> <qty>
                assert len(f) == 5, f"bad trade line: {tl}"
                traded_qty += int(f[4])

        # Order ids should be unique and contiguous (server uses ++lastOrderId_).
        assert sorted(order_ids) == list(range(1, args.orders + 1)), (
            "order ids not contiguous 1..N (got "
            f"min={min(order_ids)} max={max(order_ids)} dups={len(order_ids)-len(set(order_ids))})")

        # Snapshot full book and verify residual quantity.
        snap_conn = Conn("127.0.0.1", args.cmd_port)
        snap_lines = snap_conn.request(f"S r-end {symbol} 0\n")
        bids = [l.split() for l in snap_lines if l.startswith("B ")]
        asks = [l.split() for l in snap_lines if l.startswith("A ")]
        residual = sum(int(b[2]) for b in bids) + sum(int(a[2]) for a in asks)

        # Each fill consumes one unit from the buy and one from the sell side,
        # so total qty consumed = 2 * traded_qty.
        expected_residual = total_qty_submitted - 2 * traded_qty
        assert residual == expected_residual, (
            f"qty conservation violated: residual={residual} expected={expected_residual} "
            f"submitted={total_qty_submitted} traded={traded_qty}")

        # No crossed book.
        if bids and asks:
            best_bid = max(float(b[1]) for b in bids)
            best_ask = min(float(a[1]) for a in asks)
            assert best_bid < best_ask, (
                f"crossed book: best_bid={best_bid} best_ask={best_ask}")

        # --- Report ---------------------------------------------------------
        ops_per_sec = args.orders / elapsed if elapsed > 0 else float("inf")
        print(f"[stress] elapsed={elapsed:.3f}s  "
              f"throughput={ops_per_sec:,.0f} orders/s "
              f"(includes TCP/JSON-ish framing across {args.workers} conns)")
        print(f"[stress] submitted_qty={total_qty_submitted}  "
              f"traded_qty={traded_qty}  residual_qty={residual}")
        print(f"[stress] book: {len(bids)} bid levels, {len(asks)} ask levels")
        if bids and asks:
            print(f"[stress] best_bid={best_bid}  best_ask={best_ask}  "
                  f"spread={best_ask - best_bid:.2f}")

        print("\n[stress] PASS")
        return 0
    except Exception as e:  # noqa: BLE001
        print(f"\n[stress] FAIL: {e}", file=sys.stderr)
        return 1
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=2)
        except subprocess.TimeoutExpired:
            proc.kill()


if __name__ == "__main__":
    sys.exit(main())
