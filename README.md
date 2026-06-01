# Order Matching Engine

A low-latency crypto exchange backend built around a high-performance C++ matching engine, with a Go REST/WebSocket gateway, Python market simulator, and PostgreSQL persistence.

**Single-thread engine throughput on an Apple M4 Pro: ~4.8M orders/sec, p99 ≈ 0.8 µs** ([benchmarks](docs/benchmarks.md)).

## Architecture

```
   ┌────────────────┐    ┌────────────────┐    ┌─────────────────┐
   │ Market Sim     │    │ REST Clients   │    │ WS Subscribers  │
   │ (Python+CB WS) │    │ (curl/UI)      │    │ (browsers/bots) │
   └───────┬────────┘    └───────┬────────┘    └────────▲────────┘
           │ POST /order         │                      │
           ▼                     ▼                      │
        ┌──────────────────────────────┐    ┌───────────┴───────┐
        │      Go API (REST)           │    │ WebSocket Server  │
        │  - validates                 │    │  - fans events    │
        │  - forwards via TCP proto    │    │  - per-symbol sub │
        │  - async Postgres writer     │    │                   │
        └─────┬────────────────────────┘    └───────────▲───────┘
              │ cmd port 9001                            │ event port 9002
              ▼                                          │
       ┌─────────────────────────────────────────────────────┐
       │   C++ engine_server  (single-thread match loop)     │
       │   OrderBook · Matching · Trade event broadcast      │
       └─────────────────────────┬───────────────────────────┘
                                 │ async queue (non-blocking)
                                 ▼
                        ┌──────────────────┐
                        │ Postgres Writer  │ → PostgreSQL
                        │ (batched, raw    │
                        │  PG v3 wire)     │
                        └──────────────────┘
```

## Folder Layout

| Path | Purpose |
|---|---|
| `engine/` | C++ matching engine + `engine_server` (TCP) + `engine_bench` |
| `api/` | Go REST gateway, async Postgres writer, trade-history reader, **risk engine**, **historical replay tool** (`cmd/replay`) |
| `websocket-server/` | Go WebSocket fan-out (zero-dep RFC 6455) |
| `redis-bridge/` | Optional Redis pub/sub bridge (zero-dep RESP) for engine events |
| `fix-gateway/` | Optional FIX 4.4 gateway (single-session, NewOrderSingle/Cancel/ExecutionReport) |
| `market-simulator/` | Python generator with **live Coinbase ticker feed** |
| `database/migrations/` | Postgres schema |
| `tests/test_e2e.py` | End-to-end integration test |
| `tests/test_stress.py` | Burst stress test + invariant check |
| `tests/test_persist.py` | Persistence round-trip via throwaway Postgres |
| `tests/test_fix.py` | FIX gateway end-to-end test |
| `docs/` | Architecture, API, benchmark report |

## Prerequisites

Install Go, Postgres 16, Redis, CMake, clang, Python 3, and (optionally) `websocat`. Docker / Podman are only needed for the containerised workflow.

| Step | macOS | Debian / Ubuntu |
|---|---|---|
| Install toolchain | `brew install go postgresql@16 redis cmake llvm python@3.11 websocat` | `sudo apt install -y golang-go postgresql-16 redis-server cmake clang make python3 python3-venv websocat` |
| Start Postgres (required) | `brew services start postgresql@16` | `sudo service postgresql start` |
| Start Redis (optional, for bridge) | `brew services start redis` | `sudo service redis-server start` |

## Quick Start (native, no containers)

First-time setup (once per machine):

```bash
# Make sure Postgres is running first (see Prerequisites table above)
make db-init        # creates ome role + ome database + schema
make build          # compile engine + bench + all Go binaries → .run/bin/
```

Daily use:

```bash
make run-local      # start engine_server + api + wsserver in background
curl localhost:8080/healthz
make test           # optional: e2e + stress
make stop-local     # when done
```

`make status-local` shows PIDs/ports, `make logs` tails `.run/logs/*.log`.

Then place orders and stream events:

```bash
curl -X POST localhost:8080/order \
  -d '{"symbol":"BTC-USD","side":"SELL","type":"LIMIT","price":50000,"quantity":5}'
curl -X POST localhost:8080/order \
  -d '{"symbol":"BTC-USD","side":"BUY","type":"LIMIT","price":50000,"quantity":3}'
curl 'localhost:8080/orderbook?symbol=BTC-USD'
curl 'localhost:8080/trades?symbol=BTC-USD'

websocat 'ws://localhost:8081/stream?symbol=BTC-USD'
```

## Make targets

| Target | What it does |
|---|---|
| `make help` | List all targets |
| `make build` | Compile C++ engine + bench + all Go binaries into `.run/bin/` |
| `make build-engine` / `build-bench` / `build-go` | Build subsets |
| `make engine-cmake` / `engine-test` | CMake build + run C++ unit tests |
| `make bench` | Run the in-process matching benchmark |
| `make run-local` | Start engine + api + wsserver (PIDs in `.run/pids/`, logs in `.run/logs/`) |
| `make run-bridge` / `run-fix` / `run-sim` | Start optional Redis bridge / FIX gateway / Python simulator |
| `make status-local` / `logs` | Check running PIDs / tail logs |
| `make stop-local` | Kill everything started by `run-*` |
| `make db-init` | Create `ome` role + database + apply migrations |
| `make db-reset` | Drop and re-create the `ome` database |
| `make test` | Run e2e + stress (Python) |
| `make test-e2e` / `test-stress` / `test-persist` / `test-fix` | Individual test suites |
| `make up` / `down` | `docker compose up --build` / `down` |
| `make compose-sim` / `compose-redis` / `compose-fix` | Compose with the matching profile |
| `make clean` | Remove `.run/` |

## Quick Start (containers via Docker or Podman)

```bash
docker compose up --build                # engine + api + ws + postgres
docker compose --profile sim up          # also spin up the live simulator
docker compose --profile redis up        # also spin up redis + bridge
docker compose --profile fix up          # also spin up the FIX gateway
```

Podman works as a drop-in: `podman compose up --build` (install `podman-compose` if `podman compose` isn't wired up). In-image `HEALTHCHECK` directives produce a harmless OCI warning under Podman — compose-level healthchecks still work.

## Tests

```bash
make test            # e2e + stress (no extra deps)
make test-persist    # needs go + docker or podman (spins a throwaway Postgres)
make test-fix        # needs go (spins the FIX gateway in-process)
```

All test scripts auto-skip cleanly if their dependencies aren't present.

## API

| Method | Path | Body / Query |
|---|---|---|
| POST | `/order` | `{symbol, side, type, price, quantity}` → `{orderId, trades}` |
| POST | `/cancel` | `{orderId}` → `{cancelled}` |
| GET  | `/orderbook?symbol=BTC-USD` | bids/asks aggregated by price |
| GET  | `/trades?symbol=BTC-USD&limit=100` | recent trades from Postgres |
| GET  | `/stats` | persist queue counts, engine connectivity |
| GET  | `/risk?account=NAME` | account balance, open notional, configured limits |
| GET  | `/healthz` | liveness probe |

WebSocket: `ws://localhost:8081/stream?symbol=BTC-USD` → JSON text frames `{"type":"trade", ...}` / `{"type":"ticker", ...}` / `{"type":"book", ...}`.

## Optional services

**Risk engine** — `/order` runs every request through an in-memory limit checker (per-order notional, open notional, BUY balance). Inspect with `GET /risk?account=NAME`. Add `"account":"alice"` to the order JSON to scope reservations.

**Historical replay** — Replay recorded trades back through the API:

```bash
go run ./cmd/replay -src pg -symbol BTC-USD -speed 10 -api http://localhost:8080
go run ./cmd/replay -src csv -file ticks.csv -speed 1
```

**Redis pub/sub bridge** — `docker compose --profile redis up` starts Redis + a bridge that translates `T`/`K`/`D` engine events to channels `ome.trades.<sym>`, `ome.ticker.<sym>`, `ome.book.<sym>`:

```bash
docker exec -it order-matching-engine-redis-1 redis-cli SUBSCRIBE ome.trades.BTC-USD
```

**FIX 4.4 gateway** — `docker compose --profile fix up` exposes port 9101 speaking enough FIX to accept Logon, NewOrderSingle (D), OrderCancelRequest (F), and stream ExecutionReports (8). See `tests/test_fix.py` for a working client example.

## Order types

| Type | Behavior |
|---|---|
| `LIMIT` | Crosses against the opposite side while the price is acceptable; remainder rests in the book. |
| `MARKET` | Sweeps the opposite side until filled or the book is exhausted; never rests. |

IOC / FOK / Stop / Iceberg / Post-only are **not** implemented.

## Durability

| What | Durable? | Where |
|---|---|---|
| Executed trades | Yes | Postgres `trades` table (batched async writes from the API) |
| Submitted orders (audit) | Yes | Postgres `orders` table |
| Live order book | **No** | In-memory in `engine_server`; lost on restart |
| `orderId` counter | **No** | Resets to 1 on engine restart |
| Risk balances / open notional | **No** | In-memory in the API process |

Restarting the engine clears the book but preserves all historical trade data. Replay recorded trades back into a fresh stack with `make`-built `replay` (`go run ./api/cmd/replay -src pg -symbol BTC-USD`).

See [docs/api.md](docs/api.md), [docs/architecture.md](docs/architecture.md), [docs/benchmarks.md](docs/benchmarks.md).
