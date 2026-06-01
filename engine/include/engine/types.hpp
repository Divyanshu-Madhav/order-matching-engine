#pragma once

#include <cstdint>
#include <string>

namespace engine {

enum class Side : uint8_t { BUY, SELL };
enum class OrderType : uint8_t { LIMIT, MARKET };

using OrderId = uint64_t;
using Timestamp = uint64_t; // nanoseconds since epoch
using Quantity = uint64_t;
using Price = double;       // TODO: switch to fixed-point int64 for production

struct Order {
    OrderId   id{};
    std::string symbol;
    Side      side{Side::BUY};
    OrderType type{OrderType::LIMIT};
    Price     price{0.0};
    Quantity  quantity{0};
    Timestamp timestamp{0};
};

struct Trade {
    OrderId   buyOrderId{};
    OrderId   sellOrderId{};
    std::string symbol;
    Price     price{0.0};
    Quantity  quantity{0};
    Timestamp timestamp{0};
};

} // namespace engine
