// Package logj is a tiny JSON-line structured logger.
//
// Output format (one line per event, written to stderr):
//
//	{"ts":"2026-05-07T12:00:00.123Z","level":"info","service":"api","msg":"start","port":"8080"}
package logj

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

var (
	mu      sync.Mutex
	service = "api"
)

// SetService changes the service tag used on every log line.
func SetService(name string) { service = name }

func emit(level, msg string, kv map[string]any) {
	rec := make(map[string]any, len(kv)+4)
	rec["ts"] = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	rec["level"] = level
	rec["service"] = service
	rec["msg"] = msg
	for k, v := range kv {
		rec[k] = v
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	os.Stderr.Write(b)
	os.Stderr.Write([]byte{'\n'})
}

func Info(msg string, kv map[string]any)  { emit("info", msg, kv) }
func Warn(msg string, kv map[string]any)  { emit("warn", msg, kv) }
func Error(msg string, kv map[string]any) { emit("error", msg, kv) }

// F is a tiny helper for ad-hoc field maps.
func F(pairs ...any) map[string]any {
	m := make(map[string]any, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		k, ok := pairs[i].(string)
		if !ok {
			continue
		}
		m[k] = pairs[i+1]
	}
	return m
}
