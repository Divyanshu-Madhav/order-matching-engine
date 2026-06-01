#pragma once
//
// Tiny JSON-structured logger. Zero deps. Thread-safe.
//
// Output one line per event:
//   {"ts":"<ISO8601>","level":"info","service":"engine_server","msg":"...", ...}
//
// Use:
//   engine::log::info("server.start", {{"port", "9001"}});
//   engine::log::error("client.error", {{"err", e.what()}});

#include <cstdio>
#include <ctime>
#include <initializer_list>
#include <mutex>
#include <string>
#include <utility>

namespace engine::log {

inline const char* g_service = "engine_server";

inline std::mutex& mu() { static std::mutex m; return m; }

inline std::string isoNow() {
    timespec ts; clock_gettime(CLOCK_REALTIME, &ts);
    tm tmv; gmtime_r(&ts.tv_sec, &tmv);
    char buf[40];
    std::snprintf(buf, sizeof(buf),
        "%04d-%02d-%02dT%02d:%02d:%02d.%03ldZ",
        tmv.tm_year + 1900, tmv.tm_mon + 1, tmv.tm_mday,
        tmv.tm_hour, tmv.tm_min, tmv.tm_sec, ts.tv_nsec / 1'000'000);
    return std::string(buf);
}

inline std::string esc(const std::string& s) {
    std::string out; out.reserve(s.size() + 2);
    for (char c : s) {
        switch (c) {
            case '"':  out += "\\\""; break;
            case '\\': out += "\\\\"; break;
            case '\n': out += "\\n";  break;
            case '\r': out += "\\r";  break;
            case '\t': out += "\\t";  break;
            default:
                if (static_cast<unsigned char>(c) < 0x20) {
                    char b[8]; std::snprintf(b, sizeof(b), "\\u%04x", c);
                    out += b;
                } else out += c;
        }
    }
    return out;
}

using Field = std::pair<std::string, std::string>;
using Fields = std::initializer_list<Field>;

inline void emit(const char* level, const std::string& msg, Fields fields) {
    std::string line;
    line.reserve(128);
    line += "{\"ts\":\"" + isoNow() + "\"";
    line += ",\"level\":\""; line += level; line += "\"";
    line += ",\"service\":\""; line += g_service; line += "\"";
    line += ",\"msg\":\""; line += esc(msg); line += "\"";
    for (const auto& f : fields) {
        line += ",\""; line += esc(f.first); line += "\":\""; line += esc(f.second); line += "\"";
    }
    line += "}\n";
    std::lock_guard<std::mutex> lock(mu());
    std::fwrite(line.data(), 1, line.size(), stderr);
    std::fflush(stderr);
}

inline void info (const std::string& msg, Fields f = {}) { emit("info",  msg, f); }
inline void warn (const std::string& msg, Fields f = {}) { emit("warn",  msg, f); }
inline void error(const std::string& msg, Fields f = {}) { emit("error", msg, f); }

} // namespace engine::log
