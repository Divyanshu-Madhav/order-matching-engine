# Architecture

## Process Model

| Process | Language | Purpose |
|---|---|---|
| `engine` | C++20 | Single-threaded matching engine. Owns order books, matches incoming orders, emits trade + book-delta events. |
| `api`    | Go     | REST gateway. Validates input, assigns ids, forwards to engine via gRPC. |
| `wsserver` | Go   | WebSocket fan-out. Subscribes to engine event stream, pushes JSON to clients. |
| `simulator` | Python | Generates synthetic order flow around a real reference price. |
| `postgres` | —    | Persists orders, trades, executions. Written asynchronously by a DB-writer worker. |

## Hot Path

```
client → api (validate) → gRPC → engine (match, O(log n)) → event queue
                                                           ├→ wsserver (clients)
                                                           └→ db writer (Postgres)
```

The matching thread never touches the network or the database directly. All
side effects are pushed into a bounded queue and drained by separate threads.

## Data Structures

- **Bids**: `std::map<Price, std::deque<Order>, std::greater<Price>>`
- **Asks**: `std::map<Price, std::deque<Order>>`
- **Order index**: `std::unordered_map<OrderId, Locator>` → O(1) cancel.

Insertion and best-price access are both O(log n) on price levels;
within a level, FIFO order enforces time priority.

## Performance Targets (single thread, release build)

- Throughput: ≥ 500k limit-order submissions/sec on a modern laptop.
- p99 submit latency: < 5 µs in microbenchmarks.

These get measured by `engine_bench`.
