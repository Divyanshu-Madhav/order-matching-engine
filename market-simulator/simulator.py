"""Realistic synthetic order-flow generator.

Streams real-time ticker prices from the public Coinbase Exchange WebSocket
feed (free, no API key required) and uses the latest mid as the reference
around which Poisson-arrival, Gaussian-priced limit orders are generated and
submitted to the local REST API.

Zero external dependencies — speaks RFC 6455 WebSocket directly so the only
runtime requirement is Python 3.10+.
"""
from __future__ import annotations

import argparse
import base64
import json
import os
import random
import socket
import ssl
import struct
import sys
import threading
import time
import urllib.request
from dataclasses import dataclass

COINBASE_HOST = "ws-feed.exchange.coinbase.com"
COINBASE_PORT = 443


# ---------------------------------------------------------------------------
# Tiny WebSocket client (RFC 6455, client-side, masked, single-frame text)
# ---------------------------------------------------------------------------

def _ssl_context() -> ssl.SSLContext:
    """Build an SSL context with the best available CA bundle.

    On macOS the system Python often lacks root certs; try certifi first,
    then env var, then the system default.
    """
    try:
        import certifi  # type: ignore
        return ssl.create_default_context(cafile=certifi.where())
    except Exception:  # noqa: BLE001
        pass
    cafile = os.environ.get("SSL_CERT_FILE")
    if cafile and os.path.exists(cafile):
        return ssl.create_default_context(cafile=cafile)
    return ssl.create_default_context()


def _ws_connect(host: str, port: int, path: str = "/") -> ssl.SSLSocket:
    raw = socket.create_connection((host, port), timeout=10)
    ctx = _ssl_context()
    sock = ctx.wrap_socket(raw, server_hostname=host)
    key = base64.b64encode(os.urandom(16)).decode()
    req = (
        f"GET {path} HTTP/1.1\r\n"
        f"Host: {host}\r\n"
        f"Upgrade: websocket\r\n"
        f"Connection: Upgrade\r\n"
        f"Sec-WebSocket-Key: {key}\r\n"
        f"Sec-WebSocket-Version: 13\r\n\r\n"
    )
    sock.sendall(req.encode())

    # Read HTTP response headers.
    buf = b""
    while b"\r\n\r\n" not in buf:
        chunk = sock.recv(4096)
        if not chunk:
            raise ConnectionError("ws handshake aborted")
        buf += chunk
    if b" 101 " not in buf.split(b"\r\n", 1)[0]:
        raise ConnectionError(f"ws handshake failed: {buf[:200]!r}")
    return sock


def _ws_send_text(sock: ssl.SSLSocket, payload: str) -> None:
    data = payload.encode()
    n = len(data)
    header = bytearray([0x81])  # FIN | text
    if n < 126:
        header.append(0x80 | n)
    elif n < 65536:
        header.append(0x80 | 126)
        header += struct.pack(">H", n)
    else:
        header.append(0x80 | 127)
        header += struct.pack(">Q", n)
    mask = os.urandom(4)
    header += mask
    masked = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
    sock.sendall(bytes(header) + masked)


def _ws_recv_frame(sock: ssl.SSLSocket) -> tuple[int, bytes]:
    """Returns (opcode, payload). Server frames are unmasked per spec."""
    def recv_n(n: int) -> bytes:
        out = b""
        while len(out) < n:
            chunk = sock.recv(n - len(out))
            if not chunk:
                raise ConnectionError("ws closed")
            out += chunk
        return out

    hdr = recv_n(2)
    opcode = hdr[0] & 0x0F
    masked = hdr[1] & 0x80
    plen = hdr[1] & 0x7F
    if plen == 126:
        plen = struct.unpack(">H", recv_n(2))[0]
    elif plen == 127:
        plen = struct.unpack(">Q", recv_n(8))[0]
    mask = recv_n(4) if masked else None
    payload = recv_n(plen)
    if mask:
        payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
    return opcode, payload


# ---------------------------------------------------------------------------
# Reference price feed
# ---------------------------------------------------------------------------

@dataclass
class RefPrice:
    price: float
    last_update: float = 0.0
    lock: threading.Lock = None  # type: ignore

    def __post_init__(self):
        self.lock = threading.Lock()

    def get(self) -> float:
        with self.lock:
            return self.price

    def set(self, p: float) -> None:
        with self.lock:
            self.price = p
            self.last_update = time.time()


def coinbase_feed_thread(symbol: str, ref: RefPrice, max_failures: int = 3) -> None:
    """Background thread: subscribe to Coinbase ticker channel for `symbol`.

    After `max_failures` consecutive connect failures, gives up so the
    simulator can fall back to the static reference price instead of looping.
    """
    failures = 0
    while failures < max_failures:
        try:
            sock = _ws_connect(COINBASE_HOST, COINBASE_PORT, "/")
            sub = json.dumps({
                "type": "subscribe",
                "product_ids": [symbol],
                "channels": ["ticker"],
            })
            _ws_send_text(sock, sub)
            print(f"[feed] subscribed to Coinbase ticker for {symbol}", flush=True)
            failures = 0  # reset on successful connect

            while True:
                opcode, payload = _ws_recv_frame(sock)
                if opcode == 0x8:  # close
                    break
                if opcode not in (0x1, 0x2):
                    continue
                try:
                    msg = json.loads(payload.decode())
                except Exception:
                    continue
                if msg.get("type") == "ticker" and "price" in msg:
                    try:
                        ref.set(float(msg["price"]))
                    except (TypeError, ValueError):
                        pass
        except Exception as e:  # noqa: BLE001
            failures += 1
            print(f"[feed] error ({failures}/{max_failures}): {e}",
                  flush=True)
            time.sleep(2)
    print(f"[feed] giving up; simulator will use static reference price",
          flush=True)


# ---------------------------------------------------------------------------
# Order submission
# ---------------------------------------------------------------------------

def post_order(api_url: str, order: dict) -> None:
    req = urllib.request.Request(
        f"{api_url}/order",
        data=json.dumps(order).encode(),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=2) as resp:
            resp.read()
    except Exception as e:  # noqa: BLE001
        print(f"[post] failed: {e}", flush=True)


def generate(api_url: str, symbol: str, ref: RefPrice,
             rate: float, sigma: float, duration: float,
             aggressive_pct: float) -> None:
    """Submit Poisson-arrival limit orders.

    `aggressive_pct` of orders cross the spread (priced to take liquidity);
    the rest post passively (priced to add liquidity).
    """
    end = time.time() + duration
    sent = 0
    start = time.time()
    while time.time() < end:
        time.sleep(random.expovariate(rate))
        ref_price = ref.get()
        if ref_price <= 0:
            continue

        side = random.choice(["BUY", "SELL"])
        offset = random.gauss(0, sigma)
        # If aggressive, push price across spread; else stay on own side.
        if random.random() < aggressive_pct:
            offset = abs(offset) if side == "BUY" else -abs(offset)
        else:
            offset = -abs(offset) if side == "BUY" else abs(offset)

        price = round(ref_price + offset, 2)
        qty = random.choice([1, 1, 2, 2, 5, 10])

        post_order(api_url, {
            "symbol": symbol, "side": side, "type": "LIMIT",
            "price": price, "quantity": qty,
        })
        sent += 1
        if sent % 100 == 0:
            elapsed = time.time() - start
            print(f"[gen] sent={sent}  ref={ref_price:.2f}  "
                  f"rate={sent/elapsed:.1f}/s", flush=True)


def main() -> int:
    p = argparse.ArgumentParser()
    p.add_argument("--api", default="http://localhost:8080")
    p.add_argument("--symbol", default="BTC-USD")
    p.add_argument("--rate", type=float, default=20.0,
                   help="orders per second (lambda for Poisson)")
    p.add_argument("--sigma", type=float, default=25.0,
                   help="price stddev around ref price (in $)")
    p.add_argument("--duration", type=float, default=60.0)
    p.add_argument("--aggressive", type=float, default=0.4,
                   help="fraction of orders that cross the spread")
    p.add_argument("--no-feed", action="store_true",
                   help="skip Coinbase WS; use --ref-price as a constant")
    p.add_argument("--ref-price", type=float, default=50000.0,
                   help="initial / fallback reference price")
    args = p.parse_args()

    ref = RefPrice(price=args.ref_price)

    if not args.no_feed:
        t = threading.Thread(target=coinbase_feed_thread,
                             args=(args.symbol, ref), daemon=True)
        t.start()
        # Wait briefly for first price tick so initial orders have a real ref.
        for _ in range(50):
            if ref.last_update > 0:
                break
            time.sleep(0.1)
        if ref.last_update == 0:
            print("[main] no live tick yet; using fallback ref_price",
                  flush=True)

    print(f"[main] starting generator: symbol={args.symbol} "
          f"rate={args.rate}/s sigma={args.sigma} duration={args.duration}s "
          f"aggressive={args.aggressive}", flush=True)
    generate(args.api, args.symbol, ref,
             args.rate, args.sigma, args.duration, args.aggressive)
    return 0


if __name__ == "__main__":
    sys.exit(main())
