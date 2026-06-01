#include "engine/matching_engine.hpp"

#include <gtest/gtest.h>

using namespace engine;

static Order mk(OrderId id, Side side, double price, Quantity qty,
                OrderType t = OrderType::LIMIT) {
    return Order{id, "BTC-USD", side, t, price, qty, 0};
}

TEST(MatchingEngine, FullFill) {
    MatchingEngine eng;
    eng.submit(mk(1, Side::SELL, 100.0, 10));
    auto trades = eng.submit(mk(2, Side::BUY, 100.0, 10));
    ASSERT_EQ(trades.size(), 1u);
    EXPECT_EQ(trades[0].price, 100.0);
    EXPECT_EQ(trades[0].quantity, 10u);
    EXPECT_FALSE(eng.book("BTC-USD").bestAsk().has_value());
    EXPECT_FALSE(eng.book("BTC-USD").bestBid().has_value());
}

TEST(MatchingEngine, PartialFillRestsRemainder) {
    MatchingEngine eng;
    eng.submit(mk(1, Side::SELL, 100.0, 4));
    auto trades = eng.submit(mk(2, Side::BUY, 100.0, 10));
    ASSERT_EQ(trades.size(), 1u);
    EXPECT_EQ(trades[0].quantity, 4u);
    // Remaining 6 should rest as a bid at 100.
    EXPECT_EQ(eng.book("BTC-USD").bestBid().value(), 100.0);
}

TEST(MatchingEngine, PriceTimePriority) {
    MatchingEngine eng;
    eng.submit(mk(1, Side::SELL, 100.0, 5));   // earlier
    eng.submit(mk(2, Side::SELL, 100.0, 5));   // later, same price
    auto trades = eng.submit(mk(3, Side::BUY, 100.0, 7));
    ASSERT_EQ(trades.size(), 2u);
    EXPECT_EQ(trades[0].sellOrderId, 1u);
    EXPECT_EQ(trades[0].quantity, 5u);
    EXPECT_EQ(trades[1].sellOrderId, 2u);
    EXPECT_EQ(trades[1].quantity, 2u);
}

TEST(MatchingEngine, LimitDoesNotCrossBeyondPrice) {
    MatchingEngine eng;
    eng.submit(mk(1, Side::SELL, 105.0, 5));
    auto trades = eng.submit(mk(2, Side::BUY, 100.0, 5));
    EXPECT_TRUE(trades.empty());
    EXPECT_EQ(eng.book("BTC-USD").bestBid().value(), 100.0);
    EXPECT_EQ(eng.book("BTC-USD").bestAsk().value(), 105.0);
}

TEST(MatchingEngine, MarketSweepsMultipleLevels) {
    MatchingEngine eng;
    eng.submit(mk(1, Side::SELL, 100.0, 3));
    eng.submit(mk(2, Side::SELL, 101.0, 3));
    auto trades = eng.submit(mk(3, Side::BUY, 0.0, 5, OrderType::MARKET));
    ASSERT_EQ(trades.size(), 2u);
    EXPECT_EQ(trades[0].price, 100.0);
    EXPECT_EQ(trades[1].price, 101.0);
}

TEST(MatchingEngine, CancelWorks) {
    MatchingEngine eng;
    eng.submit(mk(1, Side::BUY, 100.0, 5));
    EXPECT_TRUE(eng.cancel(1));
    EXPECT_FALSE(eng.book("BTC-USD").bestBid().has_value());
}
