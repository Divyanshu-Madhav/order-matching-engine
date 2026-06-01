// Standalone benchmark + CLI entrypoint for the matching engine.
// Usage: engine_bench [--orders N] [--symbol BTC-USD]

#include "engine/matching_engine.hpp"

#include <algorithm>
#include <chrono>
#include <cstring>
#include <iostream>
#include <random>
#include <vector>

using namespace engine;
using clk = std::chrono::steady_clock;

int main(int argc, char** argv) {
    size_t numOrders = 1'000'000;
    std::string symbol = "BTC-USD";

    for (int i = 1; i < argc; ++i) {
        if (std::strcmp(argv[i], "--orders") == 0 && i + 1 < argc) {
            numOrders = std::stoull(argv[++i]);
        } else if (std::strcmp(argv[i], "--symbol") == 0 && i + 1 < argc) {
            symbol = argv[++i];
        }
    }

    std::cout << "Generating " << numOrders << " orders for " << symbol << "...\n";

    std::mt19937_64 rng(42);
    std::uniform_real_distribution<double> priceDist(49'900.0, 50'100.0);
    std::uniform_int_distribution<int>     qtyDist(1, 10);
    std::uniform_int_distribution<int>     sideDist(0, 1);

    std::vector<Order> orders;
    orders.reserve(numOrders);
    for (size_t i = 0; i < numOrders; ++i) {
        orders.push_back(Order{
            0, symbol,
            sideDist(rng) ? Side::BUY : Side::SELL,
            OrderType::LIMIT,
            std::round(priceDist(rng) * 100.0) / 100.0,
            static_cast<Quantity>(qtyDist(rng)),
            0
        });
    }

    MatchingEngine eng;
    std::vector<uint64_t> latenciesNs;
    latenciesNs.reserve(numOrders);

    auto t0 = clk::now();
    for (auto& o : orders) {
        auto s = clk::now();
        eng.submit(o);
        auto e = clk::now();
        latenciesNs.push_back(
            std::chrono::duration_cast<std::chrono::nanoseconds>(e - s).count());
    }
    auto t1 = clk::now();

    double seconds = std::chrono::duration<double>(t1 - t0).count();
    std::sort(latenciesNs.begin(), latenciesNs.end());
    auto pct = [&](double p) {
        return latenciesNs[std::min<size_t>(
            latenciesNs.size() - 1,
            static_cast<size_t>(p * latenciesNs.size()))];
    };

    std::cout << "Orders processed: " << numOrders << "\n";
    std::cout << "Elapsed:          " << seconds << "s\n";
    std::cout << "Throughput:       " << static_cast<uint64_t>(numOrders / seconds) << " orders/sec\n";
    std::cout << "p50 latency:      " << pct(0.50) << " ns\n";
    std::cout << "p95 latency:      " << pct(0.95) << " ns\n";
    std::cout << "p99 latency:      " << pct(0.99) << " ns\n";
    std::cout << "p99.9 latency:    " << pct(0.999) << " ns\n";
    return 0;
}
