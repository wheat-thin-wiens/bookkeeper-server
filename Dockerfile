# Stage 1
# Build Go binary
FROM golang:1.27-alpine AS builder

WORKDIR /src

# Download Go dependencies
COPY go.mod go.sum ./
RUN go mod download

# 
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
  -trimpath \
  -ldflags="-s -w" \
  -o /out/bookkeeper-server \
  ./cmd/server

# Stage 2
# Minimal runtime image
FROM alpine:3.21

RUN apk add --no-cache poppler-utils ca-certificates tzdata

RUN addgroup -g 1000 -S bookkeeper \
  && adduser -u 1000 -S -G bookkeeper bookkeeper \
  && mkdir -p /data/library /data/derived \
  && chown -R bookkeeper:bookkeeper /data

COPY --from=builder /out/bookkeeper-server /usr/local/bin/bookkeeper-server

ENV BOOKKEEPER_ADDR=:8080 \
    BOOKKEEPER_LIBRARY_DIR=/data/library \
    BOOKKEEPER_DERIVED_DIR=/data/derived

USER bookkeeper
WORKDIR /data

EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/readyz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/bookkeeper-server"]
