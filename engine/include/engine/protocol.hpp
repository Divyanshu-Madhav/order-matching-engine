#pragma once
//
// Tiny line-based wire protocol between the Go API/WS layer and the C++ engine.
// Designed to be easy to parse with bufio.Scanner / std::getline; no external
// dependencies (no protobuf, no JSON parser) so the project stays buildable
// with just a C++ compiler.
//
// Command port (default 9001) — request/response, one connection per client:
//
//   P <reqId> <symbol> <B|S> <L|M> <price> <qty>\n     place order
//   C <reqId> <orderId>\n                              cancel order
//   S <reqId> <symbol> <depth>\n                       snapshot order book
//   Q\n                                                quit
//
// Response framing:
//   R <reqId> OK <field>...                           one-line status
//   T <buyId> <sellId> <price> <qty>                  per-trade lines after a P
//   B <price> <qty>  /  A <price> <qty>               snapshot levels
//   E                                                  end of multi-line response
//
// Event port (default 9002) — server pushes one line per event, no requests:
//
//   T <symbol> <buyId> <sellId> <price> <qty> <ns>          trade event
//   K <symbol> <bestBid> <bestAsk> <ns>                     ticker event
//   D <symbol> <bidPx> <bidQty> <askPx> <askQty> <ns>       book top delta
//
// In K/D, a price of -1 means that side is empty.
//
// All numbers are decimal ASCII. Prices are doubles with up to 8 decimal
// digits. This format trades a few microseconds for radical simplicity.
