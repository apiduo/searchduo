# ---------- build ----------
FROM golang:1.23-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/search-aggregator ./cmd/server

# ---------- runtime ----------
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/search-aggregator /app/search-aggregator
COPY config.docker.json /app/config.json
EXPOSE 8080
ENTRYPOINT ["/app/search-aggregator"]
CMD ["-config", "/app/config.json"]
