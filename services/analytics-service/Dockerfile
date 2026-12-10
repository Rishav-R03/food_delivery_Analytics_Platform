FROM golang:1.26.5-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -o analytics-service \
    ./cmd/server

FROM alpine:latest

WORKDIR /app

# Copy only the binary; configuration comes from environment variables
COPY --from=builder /app/analytics-service .

EXPOSE 8081

CMD ["./analytics-service"]