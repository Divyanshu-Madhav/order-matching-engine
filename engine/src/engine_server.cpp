// engine_server: long-lived TCP server wrapping MatchingEngine.
//
// Architecture:
//   - One acceptor thread for the command port (default 9001).
//   - One thread per command connection. All engine access is serialized
//     under engineMu_ so the matching path stays deterministic / single-writer.
//   - One acceptor thread for the event port (default 9002). Each connected
//     subscriber receives every trade as a newline-delimited line.
//
// This is deliberately dependency-free (POSIX sockets only) so the project
// compiles with a stock toolchain.

#include "engine/matching_engine.hpp"
#include "engine/log.hpp"

#include <arpa/inet.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <sys/socket.h>
#include <unistd.h>

#include <atomic>
#include <cerrno>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <iostream>
#include <mutex>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

using namespace engine;

namespace {

std::mutex                engineMu;
MatchingEngine            engineInstance;

std::mutex                subsMu;
std::vector<int>          subscribers;   // event-port socket fds
std::atomic<bool>         running{true};

uint64_t nowNs() {
    return std::chrono::duration_cast<std::chrono::nanoseconds>(
        std::chrono::system_clock::now().time_since_epoch()).count();
}

void broadcastLine(const char* buf, int n) {
    if (n <= 0) return;
    std::lock_guard<std::mutex> lock(subsMu);
    for (auto it = subscribers.begin(); it != subscribers.end(); ) {
        ssize_t w = ::send(*it, buf, n, MSG_NOSIGNAL);
        if (w < 0) {
            ::close(*it);
            it = subscribers.erase(it);
        } else {
            ++it;
        }
    }
}

void broadcastTrade(const Trade& t) {
    char buf[256];
    int n = std::snprintf(buf, sizeof(buf),
        "T %s %llu %llu %.8f %llu %llu\n",
        t.symbol.c_str(),
        (unsigned long long)t.buyOrderId,
        (unsigned long long)t.sellOrderId,
        t.price,
        (unsigned long long)t.quantity,
        (unsigned long long)t.timestamp);
    broadcastLine(buf, n);
}

// K = ticker (best bid / best ask).
// D = top-of-book level update (bid_qty + ask_qty at best prices).
// Both are emitted after every match. NaN sentinels (-1) mean "empty side".
void broadcastTickerAndBook(const std::string& symbol, OrderBook& ob) {
    auto bbid = ob.bestBid();
    auto bask = ob.bestAsk();
    double bidPx = bbid.value_or(-1.0);
    double askPx = bask.value_or(-1.0);

    uint64_t bidQty = 0, askQty = 0;
    if (bbid) {
        for (const auto& o : ob.bids().begin()->second) bidQty += o.quantity;
    }
    if (bask) {
        for (const auto& o : ob.asks().begin()->second) askQty += o.quantity;
    }
    uint64_t ts = nowNs();

    char buf[320];
    int n = std::snprintf(buf, sizeof(buf),
        "K %s %.8f %.8f %llu\n",
        symbol.c_str(), bidPx, askPx, (unsigned long long)ts);
    broadcastLine(buf, n);

    n = std::snprintf(buf, sizeof(buf),
        "D %s %.8f %llu %.8f %llu %llu\n",
        symbol.c_str(),
        bidPx, (unsigned long long)bidQty,
        askPx, (unsigned long long)askQty,
        (unsigned long long)ts);
    broadcastLine(buf, n);
}

int listenOn(uint16_t port) {
    int fd = ::socket(AF_INET, SOCK_STREAM, 0);
    if (fd < 0) { perror("socket"); std::exit(1); }
    int yes = 1;
    ::setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof(yes));

    sockaddr_in addr{};
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_ANY);
    addr.sin_port = htons(port);
    if (::bind(fd, (sockaddr*)&addr, sizeof(addr)) < 0) {
        perror("bind"); std::exit(1);
    }
    if (::listen(fd, 64) < 0) { perror("listen"); std::exit(1); }
    return fd;
}

// --- Command handling --------------------------------------------------------

void writeAll(int fd, const std::string& s) {
    const char* p = s.data();
    size_t left = s.size();
    while (left) {
        ssize_t w = ::send(fd, p, left, MSG_NOSIGNAL);
        if (w <= 0) return;
        p += w; left -= (size_t)w;
    }
}

std::string doPlace(const std::string& reqId, std::istringstream& in) {
    std::string symbol, sideTok, typeTok;
    double price; uint64_t qty;
    if (!(in >> symbol >> sideTok >> typeTok >> price >> qty)) {
        return "R " + reqId + " ERR bad_args\nE\n";
    }
    Order o;
    o.side     = (sideTok == "B") ? Side::BUY : Side::SELL;
    o.type     = (typeTok == "M") ? OrderType::MARKET : OrderType::LIMIT;
    o.symbol   = symbol;
    o.price    = price;
    o.quantity = qty;
    o.timestamp = nowNs();

    std::vector<Trade> trades;
    bool emitTick = false;
    {
        std::lock_guard<std::mutex> lock(engineMu);
        o.id = engineInstance.nextOrderId();
        trades = engineInstance.submit(o);
        if (!trades.empty()) {
            emitTick = true;
            broadcastTickerAndBook(symbol, engineInstance.book(symbol));
        }
    }
    (void)emitTick;
    for (const auto& t : trades) broadcastTrade(t);

    std::ostringstream out;
    out << "R " << reqId << " OK " << o.id << " " << trades.size() << "\n";
    for (const auto& t : trades) {
        out << "T " << t.buyOrderId << " " << t.sellOrderId << " "
            << t.price << " " << t.quantity << "\n";
    }
    out << "E\n";
    return out.str();
}

std::string doCancel(const std::string& reqId, std::istringstream& in) {
    uint64_t id;
    if (!(in >> id)) return "R " + reqId + " ERR bad_args\nE\n";
    bool ok;
    {
        std::lock_guard<std::mutex> lock(engineMu);
        ok = engineInstance.cancel((OrderId)id);
    }
    std::ostringstream out;
    out << "R " << reqId << " OK " << (ok ? 1 : 0) << "\nE\n";
    return out.str();
}

std::string doSnapshot(const std::string& reqId, std::istringstream& in) {
    std::string symbol;
    size_t depth = 0;
    if (!(in >> symbol >> depth)) return "R " + reqId + " ERR bad_args\nE\n";

    std::vector<OrderBook::Level> bids, asks;
    {
        std::lock_guard<std::mutex> lock(engineMu);
        auto& ob = engineInstance.book(symbol);
        bids = ob.bidLevels(depth);
        asks = ob.askLevels(depth);
    }
    std::ostringstream out;
    out << "R " << reqId << " OK\n";
    for (const auto& l : bids) out << "B " << l.price << " " << l.quantity << "\n";
    for (const auto& l : asks) out << "A " << l.price << " " << l.quantity << "\n";
    out << "E\n";
    return out.str();
}

void serveCommandConn(int fd) {
    std::string buf;
    char tmp[4096];
    while (running) {
        ssize_t n = ::recv(fd, tmp, sizeof(tmp), 0);
        if (n <= 0) break;
        buf.append(tmp, tmp + n);

        size_t pos;
        while ((pos = buf.find('\n')) != std::string::npos) {
            std::string line = buf.substr(0, pos);
            buf.erase(0, pos + 1);
            if (line.empty()) continue;

            std::istringstream in(line);
            char cmd; std::string reqId;
            if (!(in >> cmd >> reqId)) continue;

            std::string resp;
            switch (cmd) {
                case 'P': resp = doPlace(reqId, in); break;
                case 'C': resp = doCancel(reqId, in); break;
                case 'S': resp = doSnapshot(reqId, in); break;
                case 'Q': running = false; resp = "R " + reqId + " OK bye\nE\n"; break;
                default:  resp = "R " + reqId + " ERR unknown_cmd\nE\n"; break;
            }
            writeAll(fd, resp);
        }
    }
    ::close(fd);
}

void commandAcceptor(uint16_t port) {
    int sfd = listenOn(port);
    engine::log::info("server.listen", {{"role", "command"}, {"port", std::to_string(port)}});
    while (running) {
        sockaddr_in cli{};
        socklen_t len = sizeof(cli);
        int cfd = ::accept(sfd, (sockaddr*)&cli, &len);
        if (cfd < 0) { if (running) engine::log::warn("accept.error", {{"err", std::strerror(errno)}}); continue; }
        int yes = 1;
        ::setsockopt(cfd, IPPROTO_TCP, TCP_NODELAY, &yes, sizeof(yes));
        std::thread(serveCommandConn, cfd).detach();
    }
    ::close(sfd);
}

void eventAcceptor(uint16_t port) {
    int sfd = listenOn(port);
    engine::log::info("server.listen", {{"role", "event"}, {"port", std::to_string(port)}});
    while (running) {
        sockaddr_in cli{};
        socklen_t len = sizeof(cli);
        int cfd = ::accept(sfd, (sockaddr*)&cli, &len);
        if (cfd < 0) { if (running) engine::log::warn("accept.error", {{"err", std::strerror(errno)}}); continue; }
        int yes = 1;
        ::setsockopt(cfd, IPPROTO_TCP, TCP_NODELAY, &yes, sizeof(yes));
        std::lock_guard<std::mutex> lock(subsMu);
        subscribers.push_back(cfd);
        engine::log::info("event.subscriber.added", {{"total", std::to_string(subscribers.size())}});
    }
    ::close(sfd);
}

} // namespace

int main(int argc, char** argv) {
    uint16_t cmdPort = 9001;
    uint16_t evtPort = 9002;
    for (int i = 1; i < argc; ++i) {
        if (!std::strcmp(argv[i], "--cmd-port") && i + 1 < argc)
            cmdPort = (uint16_t)std::atoi(argv[++i]);
        else if (!std::strcmp(argv[i], "--evt-port") && i + 1 < argc)
            evtPort = (uint16_t)std::atoi(argv[++i]);
    }

    std::thread cmdT(commandAcceptor, cmdPort);
    std::thread evtT(eventAcceptor, evtPort);
    cmdT.join();
    evtT.join();
    return 0;
}
