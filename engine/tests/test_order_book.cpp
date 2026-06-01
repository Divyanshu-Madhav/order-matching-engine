#include "engine/order_book.hpp"

#include <gtest/gtest.h>

using namespace engine;

TEST(OrderBook, AddAndBest) {
    OrderBook ob("BTC-USD");
    ob.addOrder(Order{1, "BTC-USD", Side::BUY,  OrderType::LIMIT, 100.0, 5, 1});
    ob.addOrder(Order{2, "BTC-USD", Side::BUY,  OrderType::LIMIT, 101.0, 3, 2});
    ob.addOrder(Order{3, "BTC-USD", Side::SELL, OrderType::LIMIT, 105.0, 4, 3});

    EXPECT_EQ(ob.bestBid().value(), 101.0);
    EXPECT_EQ(ob.bestAsk().value(), 105.0);
}

TEST(OrderBook, CancelRemovesOrder) {
    OrderBook ob("BTC-USD");
    ob.addOrder(Order{1, "BTC-USD", Side::BUY, OrderType::LIMIT, 100.0, 5, 1});
    EXPECT_TRUE(ob.cancel(1));
    EXPECT_FALSE(ob.bestBid().has_value());
    EXPECT_FALSE(ob.cancel(1));
}

TEST(OrderBook, DepthAggregatesQuantities) {
    OrderBook ob("BTC-USD");
    ob.addOrder(Order{1, "BTC-USD", Side::BUY, OrderType::LIMIT, 100.0, 5, 1});
    ob.addOrder(Order{2, "BTC-USD", Side::BUY, OrderType::LIMIT, 100.0, 7, 2});
    auto levels = ob.bidLevels();
    ASSERT_EQ(levels.size(), 1u);
    EXPECT_EQ(levels[0].price, 100.0);
    EXPECT_EQ(levels[0].quantity, 12u);
}
