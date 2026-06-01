.DEFAULT_GOAL := help

# ---------- Tunables ----------
DSN     ?= postgres://ome:ome@127.0.0.1:5432/ome
RUN_DIR ?= .run
BIN_DIR ?= $(RUN_DIR)/bin
LOG_DIR ?= $(RUN_DIR)/logs
PID_DIR ?= $(RUN_DIR)/pids

CXX        ?= clang++
CXXFLAGS   ?= -std=c++20 -O3 -pthread -Wall -Wextra
ENGINE_INC := -Iengine/include
ENGINE_SRC := engine/src/order_book.cpp engine/src/matching_engine.cpp

.PHONY: help dirs \
        build build-engine build-bench build-go \
        engine-cmake engine-test bench \
        run-local stop-local status-local logs \
        run-engine run-api run-ws run-bridge run-fix run-sim \
        db-init db-reset \
        test test-e2e test-stress test-persist test-fix \
        up down compose-redis compose-fix compose-sim \
        clean

# ---------- Help ----------
help:
	@echo "Order Matching Engine — Makefile targets"
	@echo ""
	@echo "Build:"
	@echo "  build            Build engine + all Go services into $(BIN_DIR)/"
	@echo "  build-engine     Build engine_server (clang++ one-shot, no cmake)"
	@echo "  build-bench      Build engine_bench"
	@echo "  build-go         Build api, wsserver, replay, redis-bridge, fix-gateway"
	@echo "  engine-cmake     Full CMake build (also builds gtest unit tests)"
	@echo "  engine-test      Run engine unit tests (requires engine-cmake)"
	@echo "  bench            Run engine throughput benchmark"
	@echo ""
	@echo "Run local stack (no containers):"
	@echo "  run-local        Start engine + api + wsserver in background"
	@echo "  stop-local       Stop everything started by run-local"
	@echo "  status-local     Show running service PIDs"
	@echo "  logs             Tail logs from $(LOG_DIR)/"
	@echo "  run-bridge       Also start redis-bridge (needs redis on :6379)"
	@echo "  run-fix          Also start fix-gateway on :9101"
	@echo "  run-sim          Run the Python Coinbase-fed market simulator"
	@echo ""
	@echo "Database:"
	@echo "  db-init          Create role+db+schema for local Postgres"
	@echo "  db-reset         Drop and recreate the ome database"
	@echo ""
	@echo "Tests:"
	@echo "  test             Run e2e + stress tests"
	@echo "  test-e2e         End-to-end functional test"
	@echo "  test-stress      Burst stress test (20k orders, 16 workers)"
	@echo "  test-persist     Persistence round-trip (needs docker/podman + go)"
	@echo "  test-fix         FIX gateway end-to-end test (needs go)"
	@echo ""
	@echo "Containers (docker / podman / podman-compose):"
	@echo "  up               docker compose up --build"
	@echo "  down             docker compose down -v"
	@echo "  compose-redis    Bring up the redis profile"
	@echo "  compose-fix      Bring up the fix profile"
	@echo "  compose-sim      Bring up the sim profile"
	@echo ""
	@echo "  clean            Remove $(RUN_DIR)/ and CMake build dirs"

dirs:
	@mkdir -p $(BIN_DIR) $(LOG_DIR) $(PID_DIR)

# ---------- Build ----------
build: build-engine build-bench build-go

build-engine: dirs
	$(CXX) $(CXXFLAGS) $(ENGINE_INC) $(ENGINE_SRC) engine/src/engine_server.cpp -o $(BIN_DIR)/engine_server
	@echo "→ $(BIN_DIR)/engine_server"

build-bench: dirs
	$(CXX) $(CXXFLAGS) $(ENGINE_INC) $(ENGINE_SRC) engine/src/main_bench.cpp -o $(BIN_DIR)/engine_bench
	@echo "→ $(BIN_DIR)/engine_bench"

build-go: dirs
	cd api               && go build -o ../$(BIN_DIR)/api          ./cmd/api
	cd api               && go build -o ../$(BIN_DIR)/replay       ./cmd/replay
	cd websocket-server  && go build -o ../$(BIN_DIR)/wsserver     ./cmd/wsserver
	cd redis-bridge      && go build -o ../$(BIN_DIR)/redis-bridge ./cmd/bridge
	cd fix-gateway       && go build -o ../$(BIN_DIR)/fix-gateway  ./cmd/fix-gateway
	@echo "→ Go binaries in $(BIN_DIR)/"

engine-cmake:
	cmake -S engine -B engine/build -DCMAKE_BUILD_TYPE=Release
	cmake --build engine/build -j

engine-test: engine-cmake
	ctest --test-dir engine/build --output-on-failure

bench: build-bench
	$(BIN_DIR)/engine_bench --orders 1000000

# ---------- Local run (no containers) ----------
run-local: build-engine build-go dirs
	@echo "Starting engine, api, wsserver in background..."
	@$(BIN_DIR)/engine_server --cmd-port 9001 --evt-port 9002 \
		>$(LOG_DIR)/engine.log 2>&1 & echo $$! > $(PID_DIR)/engine.pid
	@sleep 0.3
	@POSTGRES_DSN="$(DSN)" $(BIN_DIR)/api -addr :8080 -engine 127.0.0.1:9001 \
		>$(LOG_DIR)/api.log 2>&1 & echo $$! > $(PID_DIR)/api.pid
	@$(BIN_DIR)/wsserver -addr :8081 -engine-events 127.0.0.1:9002 \
		>$(LOG_DIR)/wsserver.log 2>&1 & echo $$! > $(PID_DIR)/wsserver.pid
	@sleep 0.5
	@$(MAKE) --no-print-directory status-local
	@echo ""
	@echo "Logs:    tail -f $(LOG_DIR)/*.log"
	@echo "Stop:    make stop-local"

run-bridge: build-go dirs
	@$(BIN_DIR)/redis-bridge -engine-events 127.0.0.1:9002 -redis 127.0.0.1:6379 \
		>$(LOG_DIR)/redis-bridge.log 2>&1 & echo $$! > $(PID_DIR)/redis-bridge.pid
	@echo "redis-bridge started (pid $$(cat $(PID_DIR)/redis-bridge.pid))"

run-fix: build-go dirs
	@$(BIN_DIR)/fix-gateway -addr :9101 -engine 127.0.0.1:9001 \
		>$(LOG_DIR)/fix-gateway.log 2>&1 & echo $$! > $(PID_DIR)/fix-gateway.pid
	@echo "fix-gateway started on :9101 (pid $$(cat $(PID_DIR)/fix-gateway.pid))"

run-sim:
	python3 market-simulator/simulator.py --api http://localhost:8080 \
		--symbol BTC-USD --rate 20 --sigma 25 --aggressive 0.4 --duration 999999

run-engine: build-engine
	$(BIN_DIR)/engine_server --cmd-port 9001 --evt-port 9002

run-api: build-go
	POSTGRES_DSN="$(DSN)" $(BIN_DIR)/api -addr :8080 -engine 127.0.0.1:9001

run-ws: build-go
	$(BIN_DIR)/wsserver -addr :8081 -engine-events 127.0.0.1:9002

stop-local:
	@for svc in fix-gateway redis-bridge wsserver api engine; do \
		if [ -f $(PID_DIR)/$$svc.pid ]; then \
			pid=$$(cat $(PID_DIR)/$$svc.pid); \
			if kill -0 $$pid 2>/dev/null; then \
				kill $$pid 2>/dev/null && echo "stopped $$svc (pid $$pid)"; \
			fi; \
			rm -f $(PID_DIR)/$$svc.pid; \
		fi; \
	done

status-local:
	@printf "%-13s %-7s %-8s %s\n" "Service" "PID" "Status" "Port"
	@printf "%-13s %-7s %-8s %s\n" "-------" "---" "------" "----"
	@for svc in engine api wsserver redis-bridge fix-gateway; do \
		case $$svc in \
			engine)       port="9001/9002" ;; \
			api)          port="8080" ;; \
			wsserver)     port="8081" ;; \
			redis-bridge) port="-" ;; \
			fix-gateway)  port="9101" ;; \
		esac; \
		if [ -f $(PID_DIR)/$$svc.pid ]; then \
			pid=$$(cat $(PID_DIR)/$$svc.pid); \
			if kill -0 $$pid 2>/dev/null; then \
				printf "%-13s %-7s %-8s %s\n" "$$svc" "$$pid" "running" "$$port"; \
			else \
				printf "%-13s %-7s %-8s %s\n" "$$svc" "$$pid" "DEAD" "$$port"; \
			fi; \
		else \
			printf "%-13s %-7s %-8s %s\n" "$$svc" "-" "stopped" "$$port"; \
		fi; \
	done

logs:
	tail -f $(LOG_DIR)/*.log

# ---------- Database ----------
db-init:
	@createuser -s ome 2>/dev/null || true
	@createdb -O ome ome 2>/dev/null || true
	psql -U ome -d ome -f database/migrations/0001_init.sql
	@psql -U ome -d ome -c "ALTER USER ome WITH PASSWORD 'ome';" >/dev/null
	@echo "DSN: $(DSN)"

db-reset:
	@dropdb --if-exists ome
	@createdb -O ome ome
	psql -U ome -d ome -f database/migrations/0001_init.sql

# ---------- Tests ----------
test: test-e2e test-stress

test-e2e:
	python3 tests/test_e2e.py

test-stress:
	python3 tests/test_stress.py --orders 20000 --workers 16

test-persist:
	python3 tests/test_persist.py

test-fix:
	python3 tests/test_fix.py

# ---------- Containers ----------
up:
	docker compose up --build

down:
	docker compose down -v

compose-redis:
	docker compose --profile redis up --build

compose-fix:
	docker compose --profile fix up --build

compose-sim:
	docker compose --profile sim up --build

# ---------- Clean ----------
clean: stop-local
	rm -rf $(RUN_DIR) engine/build
