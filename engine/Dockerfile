# Multi-stage build for the C++ engine.
# Builds a portable Linux binary (no -march=native so the image runs on any x86_64/arm64).
FROM debian:bookworm-slim AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    build-essential cmake git ca-certificates \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY . .
RUN cmake -S . -B build \
        -DCMAKE_BUILD_TYPE=Release \
        -DOME_NATIVE=OFF \
    && cmake --build build -j

FROM debian:bookworm-slim
# bash is needed for the /dev/tcp HEALTHCHECK; dash doesn't support it.
RUN apt-get update && apt-get install -y --no-install-recommends bash \
    && rm -rf /var/lib/apt/lists/*
# Defence in depth: non-root user.
RUN groupadd -r ome && useradd -r -g ome -u 10001 -s /usr/sbin/nologin ome
COPY --from=build /src/build/engine_bench  /usr/local/bin/engine_bench
COPY --from=build /src/build/engine_server /usr/local/bin/engine_server
USER ome
EXPOSE 9001 9002
# /dev/tcp probe via bash. The image keeps bash from build-essential's deps.
HEALTHCHECK --interval=10s --timeout=2s --start-period=3s --retries=3 \
    CMD bash -c 'exec 3<>/dev/tcp/127.0.0.1/9001' || exit 1
ENTRYPOINT ["/usr/local/bin/engine_server"]
CMD ["--cmd-port", "9001", "--evt-port", "9002"]
