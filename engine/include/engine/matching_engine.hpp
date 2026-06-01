#pragma once

#include "engine/order_book.hpp"
#include "engine/types.hpp"

#include <functional>
#include <unordered_map>
#include <vector>

namespace engine {

class MatchingEngine {
public:
    using TradeCallback = std::function<void(const Trade&)>;

    MatchingEngine() = default;

    // Submit an order. Returns generated trades. Remaining qty is placed in book
    // for LIMIT orders; MARKET orders never rest.
    std::vector<Trade> submit(Order order);

    // Cancel by id across all books. Returns true if cancelled.
    bool cancel(OrderId id);

    // Get (or create) order book for a symbol.
    OrderBook& book(const std::string& symbol);

    void setTradeCallback(TradeCallback cb) { onTrade_ = std::move(cb); }

    // Auto-assign monotonically increasing order ids if caller passes 0.
    OrderId nextOrderId() { return ++lastOrderId_; }

private:
    std::vector<Trade> matchBuy(Order& incoming, OrderBook& book);
    std::vector<Trade> matchSell(Order& incoming, OrderBook& book);

    std::unordered_map<std::string, OrderBook> books_;
    std::unordered_map<OrderId, std::string> orderSymbol_;
    TradeCallback onTrade_;
    OrderId lastOrderId_{0};
};

} // namespace engine
