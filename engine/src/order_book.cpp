#include "engine/order_book.hpp"

#include <algorithm>

namespace engine {

OrderBook::OrderBook(std::string symbol) : symbol_(std::move(symbol)) {}

void OrderBook::addOrder(const Order& order) {
    if (order.side == Side::BUY) {
        bids_[order.price].push_back(order);
    } else {
        asks_[order.price].push_back(order);
    }
    index_[order.id] = Locator{order.side, order.price};
}

bool OrderBook::cancel(OrderId id) {
    auto it = index_.find(id);
    if (it == index_.end()) return false;

    const Locator loc = it->second;
    index_.erase(it);

    auto removeFrom = [&](auto& book) {
        auto levelIt = book.find(loc.price);
        if (levelIt == book.end()) return false;
        auto& q = levelIt->second;
        auto qIt = std::find_if(q.begin(), q.end(),
            [&](const Order& o) { return o.id == id; });
        if (qIt == q.end()) return false;
        q.erase(qIt);
        if (q.empty()) book.erase(levelIt);
        return true;
    };

    return loc.side == Side::BUY ? removeFrom(bids_) : removeFrom(asks_);
}

std::optional<Price> OrderBook::bestBid() const {
    if (bids_.empty()) return std::nullopt;
    return bids_.begin()->first;
}

std::optional<Price> OrderBook::bestAsk() const {
    if (asks_.empty()) return std::nullopt;
    return asks_.begin()->first;
}

template <typename Map>
static std::vector<OrderBook::Level> collect(const Map& m, size_t depth) {
    std::vector<OrderBook::Level> out;
    out.reserve(depth ? depth : m.size());
    for (const auto& [price, q] : m) {
        Quantity total = 0;
        for (const auto& o : q) total += o.quantity;
        out.push_back({price, total});
        if (depth && out.size() >= depth) break;
    }
    return out;
}

std::vector<OrderBook::Level> OrderBook::bidLevels(size_t depth) const {
    return collect(bids_, depth);
}

std::vector<OrderBook::Level> OrderBook::askLevels(size_t depth) const {
    return collect(asks_, depth);
}

} // namespace engine
