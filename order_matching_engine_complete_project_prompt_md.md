# Project: Low-Latency Crypto Exchange Order Matching Engine

## Objective

Build a production-inspired low-latency crypto exchange backend system centered around a high-performance C++ order matching engine. The system should simulate realistic exchange infrastructure similar to modern crypto exchanges such as Coinbase, Binance, Kraken, etc.

This is NOT a CRUD project.

The focus is on:
- systems engineering
- low-latency backend design
- matching engine internals
- concurrency
- performance benchmarking
- real-time streaming
- realistic market simulation

The project should look like a serious infrastructure/system design project suitable for top-tier backend/SDE hiring.

---

# Core Problem Statement

Implement a high-performance order matching engine capable of processing tens of thousands of orders per second using price-time priority matching.

The engine should:
- maintain an order book
- support BUY and SELL orders
- perform matching using exchange-style logic
- support partial fills
- stream real-time market updates
- expose APIs for order placement and order book retrieval
- benchmark throughput and latency

The project should simulate a realistic crypto exchange backend.

---

# Functional Requirements

## 1. Order Matching Engine (CORE)

Implement the matching engine in C++.

### Supported Order Types
- Limit Orders
- Market Orders (optional but preferred)

### Supported Actions
- Place order
- Cancel order
- Match order
- Query order book

### Matching Logic
Use:
- Price-Time Priority

Rules:
- Highest BUY price gets priority
- Lowest SELL price gets priority
- Earlier timestamp wins within same price level

### Features
- Partial fills
- Full fills
- Remaining quantity persistence
- FIFO queue within price level

---

# Order Book Design

## BUY Side
Use descending price ordering.

## SELL Side
Use ascending price ordering.

Recommended data structure:

```cpp
std::map<double, std::deque<Order>, std::greater<double>> bids;
std::map<double, std::deque<Order>> asks;
```

Complexity target:
- Insert: O(log n)
- Match: O(log n)

---

# Order Structure

```cpp
enum Side {
    BUY,
    SELL
};

enum OrderType {
    LIMIT,
    MARKET
};

struct Order {
    long orderId;
    std::string symbol;
    Side side;
    OrderType type;
    double price;
    int quantity;
    long timestamp;
};
```

---

# Matching Engine Requirements

## Matching Rules

### BUY Order
BUY order matches against lowest SELL prices.

### SELL Order
SELL order matches against highest BUY prices.

### Partial Fill Handling
If:
- incoming quantity > resting quantity

then:
- partially consume incoming order
- remove resting order if fully consumed

### Remaining Quantity
If incoming order is not fully matched:
- place remaining quantity into order book

---

# Engine Architecture

The engine should be:
- single-threaded for deterministic matching
- optimized for low latency
- separated from API layer

The matching engine must NOT directly handle:
- HTTP
- WebSockets
- database operations

These should be separate services/modules.

---

# Real-Time Market Data

Implement real-time market data streaming.

## Streaming Events
- trades
- order book updates
- ticker updates

## Transport
Use WebSockets.

Example event:

```json
{
  "type": "trade",
  "symbol": "BTC-USD",
  "price": 50000,
  "quantity": 2,
  "timestamp": 123456789
}
```

---

# REST API Layer

Use:
- Go OR Node.js (preferred)
- FastAPI acceptable for simplicity

The API layer communicates with the C++ engine.

Recommended communication:
- TCP sockets
- gRPC
- shared queue

---

# Required REST APIs

## Place Order
POST /order

Example:

```json
{
  "symbol": "BTC-USD",
  "side": "BUY",
  "type": "LIMIT",
  "price": 50000,
  "quantity": 2
}
```

---

## Cancel Order
POST /cancel

```json
{
  "orderId": 123
}
```

---

## Get Order Book
GET /orderbook?symbol=BTC-USD

---

## Get Recent Trades
GET /trades?symbol=BTC-USD

---

# Database Layer

Use:
- PostgreSQL preferred
- SQLite acceptable for local version

Store:
- orders
- trades
- executions

---

# Persistence Design

Persistence must NOT block matching engine.

Implement:
- async persistence queue
- worker thread for DB writes

Flow:

```text
Matching Engine
    ↓
Persistence Queue
    ↓
DB Worker Thread
    ↓
PostgreSQL
```

---

# Realistic Market Simulation

The project must avoid unrealistic random mock traffic.

Use a hybrid data generation model.

---

# Real Data Integration

Use public crypto exchange market feeds.

Examples:
- Coinbase public WebSocket
- Binance public WebSocket

Use only:
- price feed
- ticker feed
- trade feed

DO NOT reuse external order books directly.

---

# Synthetic Order Flow Generator

Generate realistic order flow around real market prices.

The synthetic generator should:
- simulate traders
- simulate bursts
- maintain bid/ask spread
- create realistic load

---

# Order Generation Model

## Price Generation
Generate prices around reference price.

Example:

```python
price = ref_price + random.gauss(0, sigma)
```

---

## Arrival Process
Use Poisson process for realistic order arrival.

Example:

```python
inter_arrival = np.random.exponential(lambda_rate)
```

---

## Quantity Distribution
Use realistic quantity distribution.

Example:

```python
qty = random.choice([1, 2, 5, 10])
```

---

# Benchmarking Requirements

A major focus of this project is performance benchmarking.

The project MUST include:
- throughput measurement
- latency measurement
- benchmark scripts

---

# Required Metrics

Measure:
- orders/sec
- average latency
- p95 latency
- p99 latency

---

# Benchmark Harness

Implement a dedicated benchmark executable.

Example:

```bash
./engine --benchmark 1000000
```

The benchmark should:
- generate large order volumes
- measure processing time
- print performance statistics

Example output:

```text
Orders processed: 1,000,000
Elapsed time: 18.2s
Throughput: 54,945 orders/sec
p99 latency: 210 microseconds
```

---

# Important Performance Constraints

The project should demonstrate:
- low memory allocations
- efficient data structures
- minimal locking
- cache-friendly operations

Optimizations to include:
- object pooling
- pre-allocation
- contiguous memory usage

---

# Concurrency Model

Preferred:
- single-threaded matching engine
- async surrounding infrastructure

Optional advanced version:
- lock-free queues
- multi-producer architecture

---

# Tech Stack

## Core Engine
- C++17 or C++20

## API Layer
- Go OR Node.js

## Database
- PostgreSQL

## Realtime
- WebSockets

## Benchmarking
- Google Benchmark OR custom harness

## Containerization
- Docker

---

# Recommended Folder Structure

```text
/project-root
    /engine
    /api
    /websocket-server
    /market-simulator
    /database
    /benchmarks
    /tests
    /docs
```

---

# Deployment

The project should run locally using Docker Compose.

Services:
- engine
- api
- postgres
- websocket server

---

# Logging

Implement:
- structured logs
- trade execution logs
- error logs

---

# Testing Requirements

Include:
- unit tests
- matching correctness tests
- stress tests

Test scenarios:
- partial fills
- simultaneous price levels
- order cancellation
- empty order book
- large burst traffic

---

# Advanced Features (Optional but Valuable)

## 1. Historical Replay Engine
Replay real market data at configurable speeds.

## 2. Risk Engine
Basic balance validation.

## 3. Redis Pub/Sub
For market data broadcasting.

## 4. FIX Protocol Simulation
Optional advanced finance feature.

## 5. Grafana Dashboard
Visualize throughput and latency.

---

# Final Goal

The final project should demonstrate:
- backend systems engineering
- low-latency design
- realistic exchange architecture
- performance optimization
- distributed systems understanding

The implementation should feel like a simplified but serious exchange backend rather than a student CRUD application.

Provide:
- production-style architecture
- clean modular code
- realistic benchmarks
- performance-focused design
- detailed documentation
- setup instructions
- Docker support
- API documentation
- benchmark reports

