"""End-to-end FIX gateway test.

Spawns engine_server + fix-gateway, opens a TCP connection, sends Logon +
NewOrderSingle (sell), then a crossing NewOrderSingle (buy), and asserts the
gateway emits an ExecutionReport (35=8) carrying a fill (150=2 / 32=qty).

SKIPs cleanly when go is not installed (the gateway requires it to build).
"""
from __future__ import annotations

import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time

REPO = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
SOH = b"\x01"


def have(cmd):
    return shutil.which(cmd) is not None


def fix_msg(fields):
    """Build a FIX 4.4 message from an ordered list of (tag, value)."""
    body = SOH.join(f"{k}={v}".encode() for k, v in fields) + SOH
    header = b"8=FIX.4.4" + SOH + f"9={len(body)}".encode() + SOH
    full = header + body
    cs = sum(full) % 256
    return full + f"10={cs:03d}".encode() + SOH


def parse_fix(buf):
    out = {}
    for kv in buf.split(SOH):
        if b"=" in kv:
            k, v = kv.split(b"=", 1)
            out[k.decode()] = v.decode()
    return out


def read_one(sock):
    """Read exactly one FIX message from sock."""
    buf = b""
    # Read up through 10=NNN<SOH>
    while True:
        b = sock.recv(1024)
        if not b:
            return None
        buf += b
        # Look for trailer "10=NNN" + SOH
        idx = buf.find(b"10=")
        if idx >= 0 and len(buf) >= idx + 7 and buf[idx+6:idx+7] == SOH:
            msg = buf[: idx + 7]
            return msg


def main():
    if not have("go"):
        print("[fix] SKIP: go not available")
        return 0

    # Ensure engine binary exists.
    eng = "/tmp/engine_server"
    if not os.path.isfile(eng):
        print("[fix] SKIP: /tmp/engine_server missing (build it first)")
        return 0

    cmd_port = 19201
    fix_port = 19202

    eng_p = subprocess.Popen(
        [eng, "--cmd-port", str(cmd_port), "--evt-port", str(cmd_port + 1)],
        stderr=subprocess.DEVNULL,
    )

    # Build fix-gateway binary.
    bin_path = tempfile.mktemp(prefix="fix-gw-")
    try:
        print("[fix] building fix-gateway...")
        r = subprocess.run(
            ["go", "build", "-o", bin_path, "./cmd/fix-gateway"],
            cwd=os.path.join(REPO, "fix-gateway"),
            capture_output=True, text=True, timeout=120,
        )
        if r.returncode != 0:
            print(r.stderr, file=sys.stderr)
            raise RuntimeError("go build failed")

        gw_p = subprocess.Popen(
            [bin_path, "-addr", f":{fix_port}", "-engine", f"127.0.0.1:{cmd_port}"],
            stderr=subprocess.PIPE,
        )

        # Wait for both ports.
        for port in (cmd_port, fix_port):
            for _ in range(30):
                try:
                    socket.create_connection(("127.0.0.1", port), timeout=0.5).close()
                    break
                except OSError:
                    time.sleep(0.1)
            else:
                raise TimeoutError(f"port {port} did not open")

        try:
            sock = socket.create_connection(("127.0.0.1", fix_port), timeout=3)
            # Logon.
            sock.sendall(fix_msg([
                ("35", "A"), ("49", "CLIENT"), ("56", "OME"),
                ("34", "1"), ("52", "20260507-00:00:00"), ("98", "0"), ("108", "30"),
            ]))
            logon_resp = parse_fix(read_one(sock))
            assert logon_resp.get("35") == "A", f"expected logon, got {logon_resp}"
            print("[fix] logon ok")

            # New SELL order.
            sock.sendall(fix_msg([
                ("35", "D"), ("49", "CLIENT"), ("56", "OME"), ("34", "2"),
                ("52", "20260507-00:00:00"), ("11", "ord-1"), ("55", "BTC-USD"),
                ("54", "2"), ("60", "20260507-00:00:00"), ("38", "5"),
                ("40", "2"), ("44", "50000"),
            ]))
            er1 = parse_fix(read_one(sock))
            assert er1.get("35") == "8" and er1.get("150") == "0", f"expected NEW ER, got {er1}"
            print(f"[fix] sell NEW orderId={er1.get('37')}")

            # Crossing BUY.
            sock.sendall(fix_msg([
                ("35", "D"), ("49", "CLIENT"), ("56", "OME"), ("34", "3"),
                ("52", "20260507-00:00:00"), ("11", "ord-2"), ("55", "BTC-USD"),
                ("54", "1"), ("60", "20260507-00:00:00"), ("38", "3"),
                ("40", "2"), ("44", "50000"),
            ]))
            # Read the NEW report.
            er_new = parse_fix(read_one(sock))
            assert er_new.get("150") == "0", f"expected NEW first, got {er_new}"
            # Then the FILL.
            er_fill = parse_fix(read_one(sock))
            assert er_fill.get("35") == "8", f"expected ExecReport, got {er_fill}"
            assert er_fill.get("150") in ("1", "2"), f"expected fill, got {er_fill}"
            assert er_fill.get("32") == "3", f"expected lastQty=3, got {er_fill}"
            print(f"[fix] FILL lastQty={er_fill.get('32')} lastPx={er_fill.get('31')}")

            sock.close()
            print("\n[fix] PASS")
            return 0
        finally:
            gw_p.terminate()
            try:
                gw_p.wait(timeout=2)
            except subprocess.TimeoutExpired:
                gw_p.kill()
    finally:
        eng_p.terminate()
        try:
            eng_p.wait(timeout=2)
        except subprocess.TimeoutExpired:
            eng_p.kill()
        if os.path.exists(bin_path):
            os.unlink(bin_path)


if __name__ == "__main__":
    sys.exit(main())
