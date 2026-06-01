# API Reference

Base URL: `http://localhost:8080`

## POST /order

Place a new order.

```json
{
  "symbol": "BTC-USD",
  "side": "BUY",
  "type": "LIMIT",
  "price": 50000,
  "quantity": 2
}
```

Response:

```json
{ "orderId": 42, "symbol": "BTC-USD", "side": "BUY", "type": "LIMIT",
  "price": 50000, "quantity": 2, "timestamp": 1730000000000000000 }
```

## POST /cancel

```json
{ "orderId": 42 }
```

Response: `{ "cancelled": true }`

## GET /orderbook?symbol=BTC-USD

```json
{
  "symbol": "BTC-USD",
  "bids": [{"price": 49995.0, "quantity": 12}],
  "asks": [{"price": 50005.0, "quantity":  8}]
}
```

## GET /trades?symbol=BTC-USD

```json
{
  "symbol": "BTC-USD",
  "trades": [
    {"price": 50000, "quantity": 2, "timestamp": 1730000000000000000}
  ]
}
```

## WebSocket

`ws://localhost:8081/stream?symbol=BTC-USD`

Event payloads:

```json
{"type":"trade","symbol":"BTC-USD","price":50000,"quantity":2,"timestamp":...}
{"type":"book","symbol":"BTC-USD","bids":[...],"asks":[...]}
{"type":"ticker","symbol":"BTC-USD","bid":49995,"ask":50005}
```
