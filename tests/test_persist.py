"""End-to-end persistence test.

Brings up a temporary Postgres in Docker, applies the schema, runs a
mini-service that exercises the persist.Writer + persist.Reader against it
(via a small Go test program), and asserts trades round-trip correctly.

If Docker or Go are not available, the test SKIPs with a clear message.

Usage:
    python3 tests/test_persist.py
"""
from __future__ import annotations

import os
import shutil
import socket
import subprocess
import sys
import time
import uuid

REPO = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))


def have(cmd: str) -> bool:
    return shutil.which(cmd) is not None


def wait_port(host: str, port: int, timeout: float = 30.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with socket.create_connection((host, port), timeout=1.0):
                return
        except OSError:
            time.sleep(0.5)
    raise TimeoutError(f"{host}:{port} not ready within {timeout}s")


def main() -> int:
    # Prefer docker, fall back to podman. Use whichever is on PATH.
    runtime = next((c for c in ("docker", "podman") if have(c)), None)
    if runtime is None:
        print("[persist] SKIP: neither docker nor podman available")
        return 0
    if not have("go"):
        print("[persist] SKIP: go not available "
              "(persist test exercises the Go writer/reader)")
        return 0

    port = 55432  # off the default to avoid collisions
    container = f"ome-persist-test-{uuid.uuid4().hex[:8]}"
    print(f"[persist] starting postgres container via {runtime}: {container} on :{port}")

    init_sql = os.path.join(REPO, "database", "migrations", "0001_init.sql")
    assert os.path.isfile(init_sql), f"missing schema file: {init_sql}"

    run_cmd = [
        runtime, "run", "-d", "--rm",
        "--name", container,
        "-e", "POSTGRES_USER=ome",
        "-e", "POSTGRES_PASSWORD=ome",
        "-e", "POSTGRES_DB=ome",
        "-e", "POSTGRES_HOST_AUTH_METHOD=md5",
        "-p", f"{port}:5432",
        "-v", f"{init_sql}:/docker-entrypoint-initdb.d/0001_init.sql:ro",
        "postgres:16-alpine",
    ]
    cid = subprocess.check_output(run_cmd, text=True).strip()
    print(f"[persist] container id: {cid[:12]}")

    try:
        # Wait for Postgres to actually accept queries (port-open is too early).
        deadline = time.time() + 60
        while time.time() < deadline:
            r = subprocess.run(
                [runtime, "exec", container, "pg_isready", "-U", "ome"],
                capture_output=True,
            )
            if r.returncode == 0:
                break
            time.sleep(0.5)
        else:
            raise TimeoutError("postgres did not become ready")
        # Slight extra wait so init scripts complete.
        time.sleep(1.5)

        # Build a tiny Go test program that uses our persist package.
        prog = r'''
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/example/order-matching-engine/api/internal/persist"
)

func main() {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "POSTGRES_DSN required")
		os.Exit(2)
	}
	w := persist.NewWriter(dsn, persist.Options{BatchSize: 8, FlushInterval: 50 * time.Millisecond})
	go w.Run()

	// Wait for writer to connect.
	time.Sleep(2 * time.Second)

	// Push some orders + trades.
	const N = 50
	for i := 1; i <= N; i++ {
		w.EnqueueOrder(persist.OrderRecord{
			OrderID: uint64(i), Symbol: "BTC-USD", Side: "BUY", Type: "LIMIT",
			Price: 50000.0 + float64(i), Quantity: uint64(i % 10 + 1),
		})
		if i%2 == 0 {
			w.EnqueueTrade(persist.TradeRecord{
				Symbol: "BTC-USD", BuyOrderID: uint64(i - 1), SellOrderID: uint64(i),
				Price: 50000.0 + float64(i), Quantity: 1,
			})
		}
	}

	// Wait for batches to flush.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		fo, ft, do, dt := w.Stats()
		if fo >= N && ft >= N/2 {
			fmt.Printf("flushed orders=%d trades=%d dropped(o=%d t=%d)\n", fo, ft, do, dt)
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	r := persist.NewReader(dsn)
	rows, err := r.RecentTrades("BTC-USD", 100)
	if err != nil {
		fmt.Fprintln(os.Stderr, "reader:", err)
		os.Exit(3)
	}
	fmt.Printf("reader returned %d trade rows\n", len(rows))
	if len(rows) < N/2 {
		fmt.Fprintf(os.Stderr, "expected at least %d rows, got %d\n", N/2, len(rows))
		os.Exit(4)
	}
	// Spot-check one row.
	if rows[0].Symbol != "BTC-USD" || rows[0].Quantity != 1 {
		fmt.Fprintf(os.Stderr, "spot check failed: %+v\n", rows[0])
		os.Exit(5)
	}
	fmt.Println("OK")
}
'''
        prog_dir = os.path.join(REPO, "api", "cmd", "_persisttest")
        os.makedirs(prog_dir, exist_ok=True)
        prog_path = os.path.join(prog_dir, "main.go")
        with open(prog_path, "w") as f:
            f.write(prog)

        try:
            env = os.environ.copy()
            env["POSTGRES_DSN"] = f"postgres://ome:ome@127.0.0.1:{port}/ome"
            print(f"[persist] running Go round-trip test...")
            r = subprocess.run(
                ["go", "run", "./cmd/_persisttest"],
                cwd=os.path.join(REPO, "api"),
                env=env, capture_output=True, text=True, timeout=120,
            )
            print(r.stdout)
            if r.returncode != 0:
                print(r.stderr, file=sys.stderr)
                raise RuntimeError(f"go test exited {r.returncode}")
            assert "OK" in r.stdout, "Go test did not print OK"
        finally:
            shutil.rmtree(prog_dir, ignore_errors=True)

        print("\n[persist] PASS")
        return 0
    except Exception as e:  # noqa: BLE001
        print(f"\n[persist] FAIL: {e}", file=sys.stderr)
        return 1
    finally:
        subprocess.run([runtime, "rm", "-f", container],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


if __name__ == "__main__":
    sys.exit(main())
