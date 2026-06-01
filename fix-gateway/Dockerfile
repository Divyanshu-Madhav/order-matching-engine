FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download || true
COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/fix-gateway ./cmd/fix-gateway

FROM gcr.io/distroless/static-debian12:nonroot
USER nonroot:nonroot
COPY --from=build /out/fix-gateway /fix-gateway
EXPOSE 9101
ENTRYPOINT ["/fix-gateway"]
