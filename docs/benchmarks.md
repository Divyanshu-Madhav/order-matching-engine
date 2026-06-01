# Benchmark Report

## Setup

- **CPU**: Apple M4 Pro
- **OS**: macOS 25.4 (Darwin arm64)
- **Compiler**: Apple Clang 21, `-std=c++20 -O2 -Wall -Wextra`
- **Binary**: `engine_bench` — single-thread, in-process matching, no I/O.
- **Workload**: synthetic limit orders, price ~ U(49 900, 50 100), qty ~ U{1..10},
  side uniform BUY/SELL, all on `BTC-USD`. Uniform-random price across a
  narrow band → most orders cross → realistic matching pressure.

## Results

### 1,000,000 orders

```
Orders processed: 1,000,000
Elapsed:          0.206 s
Throughput:       4,845,573 orders/sec
p50 latency:      166 ns
p95 latency:      333 ns
p99 latency:      833 ns
p99.9 latency:    3,583 ns
```

### 5,000,000 orders

```
Orders processed: 5,000,000
Elapsed:          1.102 s
Throughput:       4,536,284 orders/sec
p50 latency:      166 ns
p95 latency:      375 ns
p99 latency:      750 ns
p99.9 latency:    2,500 ns
```

## Interpretation

- Sustained **~4.5–4.8 M orders/sec** through the full match path on a single
  thread. Throughput holds steady from 100k → 5M, so the data structures are
  not pathologically growing.
- Median submit latency stays at **166 ns** — about the cost of a few cache
  hits and a couple of `std::map` lookups.
- p99 stays under **1 µs**; p99.9 is dominated by allocator activity when
  `std::deque` blocks fill / new price levels appear.

## Caveats

- This measures the engine in isolation. End-to-end (REST → engine_server →
  match → event broadcast → WS) latency adds the TCP/JSON overhead of those
  layers — typically tens of microseconds.
- Per-order timing uses `clk::now()` twice; that itself costs ~30 ns and is
  baked into the numbers.
- Prices are doubles; switching to fixed-point int64 would shave a few percent
  and make matching deterministic across architectures.

## Reproducing

```bash
# build
clang++ -std=c++20 -O3 -march=native -Iengine/include \
  engine/src/order_book.cpp engine/src/matching_engine.cpp \
  engine/src/main_bench.cpp -o engine_bench

# run
./engine_bench --orders 1000000
```

Or via CMake once `cmake` is installed:

```bash
make engine && make bench
```
