#pragma once

#include "engine/types.hpp"

#include <deque>
#include <functional>
#include <map>
#include <optional>
#include <unordered_map>
#include <vector>

namespace engine {

class OrderBook {
public:
    explicit OrderBook(std::string symbol);

    // Insert resting order (assumes it did not fully match).
    void addOrder(const Order& order);

    // Cancel by id. Returns true if removed.
    bool cancel(OrderId id);

    // Best prices.
    std::optional<Price> bestBid() const;
    std::optional<Price> bestAsk() const;

    // Snapshots for API/WS layer. depth = 0 → full book.
    struct Level { Price price; Quantity quantity; };
    std::vector<Level> bidLevels(size_t depth = 0) const;
    std::vector<Level> askLevels(size_t depth = 0) const;

    const std::string& symbol() const { return symbol_; }

    // Internal access for the matching engine.
    using BidMap = std::map<Price, std::deque<Order>, std::greater<Price>>;
    using AskMap = std::map<Price, std::deque<Order>>;

    BidMap& bids() { return bids_; }
    AskMap& asks() { return asks_; }

private:
    struct Locator {
        Side  side;
        Price price;
    };

    std::string symbol_;
    BidMap bids_;
    AskMap asks_;
    std::unordered_map<OrderId, Locator> index_;
};

} // namespace engine
