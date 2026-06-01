#include "engine/matching_engine.hpp"

#include <chrono>

namespace engine {

namespace {
Timestamp nowNs() {
    return static_cast<Timestamp>(
        std::chrono::duration_cast<std::chrono::nanoseconds>(
            std::chrono::steady_clock::now().time_since_epoch()).count());
}
} // namespace

OrderBook& MatchingEngine::book(const std::string& symbol) {
    auto it = books_.find(symbol);
    if (it == books_.end()) {
        it = books_.emplace(symbol, OrderBook{symbol}).first;
    }
    return it->second;
}

std::vector<Trade> MatchingEngine::submit(Order order) {
    if (order.id == 0) order.id = nextOrderId();
    if (order.timestamp == 0) order.timestamp = nowNs();

    auto& ob = book(order.symbol);
    std::vector<Trade> trades = (order.side == Side::BUY)
        ? matchBuy(order, ob)
        : matchSell(order, ob);

    if (order.type == OrderType::LIMIT && order.quantity > 0) {
        ob.addOrder(order);
        orderSymbol_[order.id] = order.symbol;
    }

    if (onTrade_) for (const auto& t : trades) onTrade_(t);
    return trades;
}

bool MatchingEngine::cancel(OrderId id) {
    auto it = orderSymbol_.find(id);
    if (it == orderSymbol_.end()) return false;
    bool ok = book(it->second).cancel(id);
    if (ok) orderSymbol_.erase(it);
    return ok;
}

std::vector<Trade> MatchingEngine::matchBuy(Order& incoming, OrderBook& ob) {
    std::vector<Trade> trades;
    auto& asks = ob.asks();

    while (incoming.quantity > 0 && !asks.empty()) {
        auto bestIt = asks.begin();
        Price bestPrice = bestIt->first;

        // For LIMIT, stop when best ask exceeds limit price.
        if (incoming.type == OrderType::LIMIT && bestPrice > incoming.price) break;

        auto& queue = bestIt->second;
        while (incoming.quantity > 0 && !queue.empty()) {
            Order& resting = queue.front();
            Quantity fill = std::min(incoming.quantity, resting.quantity);

            trades.push_back(Trade{
                incoming.id, resting.id, incoming.symbol,
                resting.price, fill, nowNs()
            });

            incoming.quantity -= fill;
            resting.quantity  -= fill;
            if (resting.quantity == 0) {
                orderSymbol_.erase(resting.id);
                queue.pop_front();
            }
        }
        if (queue.empty()) asks.erase(bestIt);
    }
    return trades;
}

std::vector<Trade> MatchingEngine::matchSell(Order& incoming, OrderBook& ob) {
    std::vector<Trade> trades;
    auto& bids = ob.bids();

    while (incoming.quantity > 0 && !bids.empty()) {
        auto bestIt = bids.begin();
        Price bestPrice = bestIt->first;

        if (incoming.type == OrderType::LIMIT && bestPrice < incoming.price) break;

        auto& queue = bestIt->second;
        while (incoming.quantity > 0 && !queue.empty()) {
            Order& resting = queue.front();
            Quantity fill = std::min(incoming.quantity, resting.quantity);

            trades.push_back(Trade{
                resting.id, incoming.id, incoming.symbol,
                resting.price, fill, nowNs()
            });

            incoming.quantity -= fill;
            resting.quantity  -= fill;
            if (resting.quantity == 0) {
                orderSymbol_.erase(resting.id);
                queue.pop_front();
            }
        }
        if (queue.empty()) bids.erase(bestIt);
    }
    return trades;
}

} // namespace engine
