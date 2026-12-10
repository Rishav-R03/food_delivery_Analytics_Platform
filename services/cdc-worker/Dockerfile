FROM golang:1.26.5-alpine AS builder

WORKDIR /app

# Best practice: Copy dependency files first for Docker layer caching
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -o cdc-worker \
    ./cmd/worker

FROM alpine:latest

WORKDIR /app

# Configuration comes from environment variables, so only the binary is needed
COPY --from=builder /app/cdc-worker .
CMD ["./cdc-worker"]