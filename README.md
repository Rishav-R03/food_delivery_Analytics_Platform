# Food Delivery Analytics Platform

[![CI](https://github.com/Rishav-R03/food_delivery_Analytics_Platform/actions/workflows/ci.yml/badge.svg)](https://github.com/Rishav-R03/food_delivery_Analytics_Platform/actions/workflows/ci.yml)

A production-inspired backend system, written in Go, that shows how a food delivery company records orders in a transactional database and turns them into near-real-time business analytics with **Change Data Capture (CDC)**.

An order written to the OLTP database is captured by a PostgreSQL trigger into a **transactional outbox**, delivered **at least once** by a CDC worker, flattened into a denormalized fact table in a separate OLAP database, and served through a low-latency analytics API. A built-in **reconciliation check** proves that the two databases agree to the paisa.

> **Why this project matters for Finance and Data teams:** it covers the core pattern behind most fintech, payments and analytics backends. Money moves through ACID transactions with idempotent APIs and integer-paise arithmetic. Events can't be lost, even when a service crashes. Reporting runs on a separate read-optimized store, and an automated control shows it matches the source of truth.

### Highlights (measured locally on Docker Desktop)

- **19,594 orders** created under k6 load (up to 100 virtual users) with **0% errors** and **p95 = 20 ms**.
- **1,966 simulated client retries**, all answered with the original order. **10 concurrent requests** with the same `Idempotency-Key` created **exactly one** order.
- **CDC worker killed** while 50 orders were placed. After restart, all 50 synced automatically and reconciliation reported **0 mismatches**.
- After the full load test, OLTP and OLAP agree exactly: **19,648 orders and ₹1,56,78,870.00 on both sides**.

---

## Table of Contents

- [Problem Statement](#problem-statement)
- [Project Scope](#project-scope)
- [Architecture](#architecture)
- [Tech Stack](#tech-stack)
- [Functional Features](#functional-features)
- [Non-Functional Features](#non-functional-features)
- [Data Model](#data-model)
- [API Reference](#api-reference)
- [Observability](#observability)
- [Getting Started](#getting-started)
- [Reliability Demo](#reliability-demo)
- [Testing](#testing)
- [Load Testing](#load-testing)
- [Benchmark Results](#benchmark-results)
- [Project Structure](#project-structure)
- [Key Engineering Decisions](#key-engineering-decisions)
- [Known Limitations](#known-limitations)
- [Future Enhancements](#future-enhancements)
- [What This Project Demonstrates](#what-this-project-demonstrates)
- [License](#license)

---

## Problem Statement

Transactional databases are designed for fast, consistent writes, such as placing an order. They are a poor fit for analytical queries such as *"what is the total revenue and average order value for restaurant X?"* Those queries need multi-table joins and full scans that compete with live traffic for resources.

This platform separates the two workloads, and makes sure that moving data between them never loses or double-counts money:

| Concern | Store | Optimized for |
|---|---|---|
| Placing orders | **OLTP**: normalized PostgreSQL (3NF) | Integrity, ACID transactions, fast single-row writes |
| Reporting | **OLAP**: denormalized `fact_order_sales` | Join-free aggregations, index-only scans |
| Keeping them in sync | **Outbox + CDC worker** | At-least-once delivery, idempotent loads, near-real-time propagation |
| Proving they agree | **Reconciliation check** | Exact per-day, per-restaurant comparison of order count and revenue |

---

## Project Scope

### In Scope

- A **transactional Order Service** with **idempotency keys** and **server-side pricing**, which writes an order and its line items atomically.
- A **normalized OLTP schema** (restaurants, customers, menu items, orders, order items) with foreign keys and check constraints.
- **Database-level change capture**: a PostgreSQL trigger writes a **transactional outbox** row in the same transaction as every order, and sends `pg_notify` as a wake-up signal.
- A **CDC Worker** that drains the outbox with retries and a dead-letter state, enriches each event with joined data, and **idempotently upserts** it into an OLAP fact table.
- An **OLTP ↔ OLAP reconciliation** endpoint and periodic job.
- An **Analytics Service** that serves restaurant-level KPIs (order count, revenue, average order value) from the fact table.
- **Exact money handling**: integer paise in Go and `NUMERIC` in PostgreSQL. No floating point anywhere on the money path.
- **Observability**: Prometheus metrics for HTTP traffic, query latency, CDC throughput, backlog, lag and reconciliation status.
- **Performance validation**: k6 load tests with explicit latency and error-rate SLAs, including idempotent-retry checks.
- **A browser demo console** (plain HTML/JS behind an nginx reverse proxy) to place orders, fire concurrent duplicates and load bursts, and watch analytics, reconciliation and live Prometheus metrics.
- **One-command local environment** with Docker Compose (two databases, three services, the demo console, Prometheus).

### Out of Scope (for now)

- Authentication, authorization and multi-tenancy.
- Payment capture, refunds and order status transitions after creation.
- A customer-facing frontend. The demo console is a testing and demonstration tool, not a product UI.
- Cloud deployment, Kubernetes and horizontal autoscaling.
- Message brokers (Kafka) and log-based CDC (Debezium).

---

## Architecture

```mermaid
flowchart LR
    Client([Client]) -->|POST /orders<br/>Idempotency-Key| OS[Order Service<br/>:8000]
    OS -->|one transaction:<br/>order + item + idempotency key| OLTP[(OLTP DB<br/>PostgreSQL :5432)]
    OLTP -->|AFTER INSERT trigger<br/>writes order_outbox row| OLTP
    OLTP -.->|pg_notify wake-up| CDC[CDC Worker<br/>:8082]
    CDC -->|poll outbox<br/>FOR UPDATE SKIP LOCKED| OLTP
    CDC -->|idempotent UPSERT<br/>with retries| OLAP[(OLAP DB<br/>PostgreSQL :5433)]
    CDC -->|reconcile counts + revenue| OLAP
    Dash([Dashboard / BI client]) -->|GET /analytics/dashboard| AS[Analytics Service<br/>:8081]
    AS -->|aggregate query| OLAP
    P[Prometheus<br/>:9090] -. scrape /metrics .-> OS
    P -. scrape /metrics .-> CDC
    P -. scrape /metrics .-> AS
    UI[Demo console<br/>nginx :3000] -.->|/api/* reverse proxy| OS & AS & CDC & P
```

### End-to-End Data Flow

1. **Order placed:** `POST /orders` is validated. In **one transaction**, the Order Service reads the item's price from `menu_items`, inserts the order and its line item, and stores the `Idempotency-Key` with the result.
2. **Change captured durably:** the `trigger_order_created` trigger inserts a row into `order_outbox` **in the same transaction** and sends `pg_notify('order_events')`. If the transaction rolls back, neither the order nor its event exists.
3. **Worker woken:** the CDC Worker is listening on `order_events`, so the notification wakes it immediately. It also polls every 5 s and drains the outbox on startup, so a missed notification or a crashed worker only delays delivery and never loses an event.
4. **Batch claimed:** the worker locks up to 100 pending outbox rows with `FOR UPDATE SKIP LOCKED`, so multiple worker replicas never process the same event.
5. **Enrichment:** for each event, the worker re-reads the committed order from OLTP, joins restaurant, customer and line-item data, and computes the item count and order total in paise.
6. **Load:** the worker upserts one denormalized row into `fact_order_sales` (`ON CONFLICT (order_id) DO UPDATE`). It retries failures with exponential backoff, marks successful events `processed_at`, and dead-letters events that keep failing.
7. **Verify:** a reconciler compares per-day, per-restaurant order counts and revenue between OLTP and OLAP, every minute and on demand.
8. **Serve:** the Analytics Service answers KPI queries straight from the fact table with no joins.

---

## Tech Stack

| Layer | Technology |
|---|---|
| Language | Go 1.26 |
| HTTP routing | [chi v5](https://github.com/go-chi/chi) |
| Database driver | [pgx v5](https://github.com/jackc/pgx) (connection pooling via `pgxpool`) |
| CDC wake-up listener | [lib/pq](https://github.com/lib/pq) `pq.Listener` (auto-reconnecting LISTEN/NOTIFY client) |
| Validation | [go-playground/validator v10](https://github.com/go-playground/validator) |
| Config | Environment variables with local-dev defaults (see [.env.example](.env.example)) |
| Databases | PostgreSQL 16 (separate OLTP and OLAP instances) |
| Migrations | [golang-migrate](https://github.com/golang-migrate/migrate) (versioned up/down SQL) |
| Observability | Prometheus (`client_golang`) |
| Load testing | [k6](https://k6.io/) |
| Packaging | Multi-stage Docker builds (static `CGO_ENABLED=0` binaries on Alpine), Docker Compose |

---

## Functional Features

### 1. Order Management (Order Service)

- **Create order:** `POST /orders` accepts a customer, a restaurant, a menu item and a quantity.
- **Idempotency keys:** an optional `Idempotency-Key` header makes retries safe.
  - A retry with the same key and body returns the **original order** (`200 OK`, header `Idempotent-Replayed: true`) and creates nothing new.
  - Reusing a key with a **different** body is rejected with `422`.
  - Concurrent duplicates are handled by the database: the key is saved inside the order transaction behind a unique index. If two requests race, the second waits for the first to commit, rolls back its own order and returns the first one's result.
- **Server-side pricing:** the price comes from `menu_items`, never from the client. An item that doesn't belong to the requested restaurant is rejected with `422`.
- **Exact money:** amounts are integer **paise** in Go and `NUMERIC` in PostgreSQL. Responses return `total_amount_paise` and `currency`.
- **Input validation:** all fields are required and must be `> 0`, and `quantity` must be at most 100. Malformed JSON or invalid fields return `400`. Unknown customers return `422` instead of a raw database error.
- **Atomic writes:** the order, its line item and its idempotency record are written in **one transaction**, with a deferred rollback.
- **Request deadline:** each call has a **2-second context timeout** (configurable with `CREATE_ORDER_TIMEOUT`). If it is exceeded, the client gets `504 Gateway Timeout`.
- **Health endpoint:** `GET /health`.
- **Graceful shutdown:** on `SIGINT` / `SIGTERM` (for example `docker stop`), the server stops accepting connections and lets in-flight orders finish (up to 5 s) before closing the database pool. HTTP server read, write and idle timeouts protect against slow or stuck clients.

### 2. Change Data Capture Pipeline (CDC Worker)

- **Transactional outbox:** the order trigger writes an `order_outbox` row atomically with the order. No application code has to remember to publish an event, and no event can exist for a rolled-back order.
- **At-least-once delivery:** an event is marked `processed_at` only after it has landed in OLAP. If the worker crashes before then, the event is picked up again.
- **Effectively exactly-once results:** combined with the idempotent upsert on `order_id`, redelivered events never double-count revenue.
- **Catch-up on startup:** orders placed while the worker was down are synced as soon as it restarts. The migration also backfills every existing order into the outbox.
- **Low latency without depending on NOTIFY:** `pg_notify` wakes the worker immediately, and a 5-second poll covers missed notifications and reconnects.
- **Retries and dead-lettering:** each event gets 3 in-process attempts with exponential backoff (100 ms, 200 ms) and a 5-second timeout per attempt. An event that fails in 5 separate batches is dead-lettered. Its `attempts` and `last_error` are kept in the table for inspection.
- **Horizontally safe:** `FOR UPDATE SKIP LOCKED` lets several worker replicas share the outbox without double-processing events.
- **Reconciliation:** `GET /reconciliation` (also run every minute) compares order count and revenue for every (day, restaurant) between OLTP and OLAP. It reports `ok`, `lagging` (mismatches while events are still pending) or `mismatch`.
- **Graceful shutdown** on `SIGINT` / `SIGTERM`.

### 3. Analytics API (Analytics Service)

- **Restaurant dashboard:** `GET /analytics/dashboard?restaurant_id={id}` returns total orders, total revenue, average order value (all money in paise) and the restaurant name.
- **Clear error semantics:** an unknown or order-less restaurant returns `404 Not Found`, not a server error.
- **Join-free queries:** every metric comes from the single `fact_order_sales` table.
- **Covering index:** `(restaurant_id, restaurant_name) INCLUDE (total_order_amount, total_item_count)` allows index-only aggregation.
- **Health endpoint and graceful shutdown**, with the same server timeouts as the Order Service.

### 4. Developer Tooling

- `make up` / `make down` / `make logs`: manage the stack.
- `make migrate`: apply OLTP and OLAP migrations with a containerized golang-migrate.
- `make seed`: load sample restaurants, customers and menu items.
- `make psql` / `make analytics`: open SQL shells on each database.
- `make test`: run `go vet` and the unit tests for every service.
- Every target except `make test` needs only Docker and Make, with no local `migrate` or `psql` install. It works the same from PowerShell, Git Bash, macOS or Linux. `make test` needs a local Go toolchain.

---

## Non-Functional Features

| Category | What is implemented |
|---|---|
| **Performance** | Connection pooling (`pgxpool`) in every service; a denormalized fact table that removes joins from the read path; composite, covering and partial indexes; static Go binaries with small Alpine images. Measured order API latency: **p95 = 20 ms, p99 = 32 ms** at 100 VUs. |
| **Performance SLAs (k6)** | Order Service: p95 < 200 ms, p99 < 500 ms, error rate < 1% at up to 100 VUs. Analytics Service: p95 < 150 ms, p99 < 300 ms, error rate < 1% at up to 50 VUs. |
| **Financial correctness** | Idempotent order creation, server-side pricing, integer-paise arithmetic, `NUMERIC` money columns, and a unique `order_id` in the fact table. |
| **Data integrity** | ACID transactions, foreign keys, `CHECK` constraints, and an event that is atomic with its order. |
| **Delivery guarantees** | At-least-once outbox delivery plus idempotent upserts give **effectively exactly-once** analytics, verified by reconciliation. |
| **Consistency** | **Eventual consistency** between OLTP and OLAP, with no partial or phantom orders. Freshness is exported as `cdc_replication_lag_seconds`. |
| **Reliability and fault tolerance** | Survives CDC worker crashes (catch-up on restart) and OLAP outages (retries, then dead-lettering). Health-gated startup, `restart: unless-stopped`, an auto-reconnecting listener plus a polling fallback, per-attempt timeouts and graceful worker shutdown. |
| **Observability** | RED metrics (Rate, Errors, Duration) on every HTTP route, OLTP write and OLAP query latency histograms, CDC throughput, retries, backlog, dead-letter count, replication lag and reconciliation mismatches. Prometheus scrapes every 5 s. |
| **Maintainability** | A layered architecture in each service (`handler → service → repository → model`), constructor dependency injection, versioned and reversible SQL migrations, and one Go module per service. |
| **Isolation and scalability** | OLTP and OLAP are physically separate, so reporting load cannot degrade order placement. The HTTP services are stateless, and the CDC worker can run as several replicas (`SKIP LOCKED`). |
| **Portability** | The whole platform starts with a single `docker compose up --build` command. |

---

## Data Model

### OLTP: Normalized (3NF)

```mermaid
erDiagram
    RESTAURANTS ||--o{ MENU_ITEMS : offers
    RESTAURANTS ||--o{ ORDERS : receives
    CUSTOMERS   ||--o{ ORDERS : places
    ORDERS      ||--|{ ORDER_ITEMS : contains
    MENU_ITEMS  ||--o{ ORDER_ITEMS : "ordered as"
    ORDERS      ||--o| IDEMPOTENCY_KEYS : "deduplicated by"
    ORDERS      ||--|{ ORDER_OUTBOX : emits

    RESTAURANTS { int restaurant_id PK  varchar name  varchar city  timestamptz created_at }
    CUSTOMERS   { int customer_id PK  varchar name  varchar email UK  timestamptz created_at }
    MENU_ITEMS  { int item_id PK  int restaurant_id FK  varchar item_name  numeric price }
    ORDERS      { bigint order_id PK  int customer_id FK  int restaurant_id FK  varchar status  timestamptz created_at }
    ORDER_ITEMS { bigint order_item_id PK  bigint order_id FK  int item_id FK  int quantity  numeric price }
    IDEMPOTENCY_KEYS { varchar idempotency_key PK  char request_hash  bigint order_id FK  bigint total_amount_paise }
    ORDER_OUTBOX { bigint event_id PK  bigint order_id FK  varchar event_type  timestamptz processed_at  int attempts  text last_error }
```

| Migration | Purpose |
|---|---|
| `001`–`005` | Core 3NF tables |
| `006`–`007` | Order trigger function and `AFTER INSERT` trigger |
| `008` | `idempotency_keys` table |
| `009` | `order_outbox` table with a partial index on pending events |
| `010` | Trigger writes the outbox and sends NOTIFY; backfills existing orders |

### OLAP: Denormalized Fact Table

`fact_order_sales` has one row per order (grain = order):

| Column | Type | Notes |
|---|---|---|
| `fact_id` | `BIGSERIAL` PK | Surrogate key |
| `order_id` | `BIGINT UNIQUE` | Natural key, used as the upsert conflict target |
| `date_key` | `INTEGER` | `YYYYMMDD`, ready for a date dimension |
| `restaurant_id`, `customer_id` | `INTEGER` | Dimension keys |
| `restaurant_name`, `restaurant_city`, `customer_name` | `VARCHAR` | Denormalized attributes |
| `total_item_count` | `INTEGER` | Sum of line-item quantities |
| `total_order_amount` | `NUMERIC(12,2)` | Sum of `quantity × price` |
| `order_status` | `VARCHAR(30)` | |
| `created_at` | `TIMESTAMPTZ` | Event time |

**Indexes:** `restaurant_id`, `date_key`, `(restaurant_id, date_key)`, `(order_status, created_at)`, `(restaurant_id, created_at)`, plus a covering index `(restaurant_id, restaurant_name) INCLUDE (total_order_amount, total_item_count)`.

---

## API Reference

### Order Service: `http://localhost:8000`

#### `POST /orders`

Headers: `Content-Type: application/json`, and optionally `Idempotency-Key: <unique string, max 255 chars>`.

```json
{
  "customer_id": 1,
  "restaurant_id": 1,
  "item_id": 1,
  "quantity": 2
}
```

Response:

```json
{
  "order_id": 42,
  "total_amount_paise": 39800,
  "currency": "INR"
}
```

| Status | Meaning |
|---|---|
| `201 Created` | Order created |
| `200 OK` | Retry of an earlier request with the same `Idempotency-Key`. Returns the original order, with the header `Idempotent-Replayed: true` |
| `400 Bad Request` | Malformed JSON, failed validation, or an `Idempotency-Key` that is too long |
| `422 Unprocessable Entity` | Item doesn't belong to the restaurant, unknown customer, or key reused with a different body |
| `500 Internal Server Error` | Unexpected database error |
| `504 Gateway Timeout` | The transaction exceeded the 2 s deadline |

Any `price` field sent by the client is ignored, because the server prices the order.

#### `GET /health`: returns `200 healthy`
#### `GET /metrics`: Prometheus metrics

### Analytics Service: `http://localhost:8081`

#### `GET /analytics/dashboard?restaurant_id=1`

```json
{
  "restaurant_name": "Burger House",
  "total_orders": 1280,
  "total_revenue_paise": 25472000,
  "avg_order_value_paise": 19900,
  "currency": "INR"
}
```

| Status | Meaning |
|---|---|
| `200 OK` | KPI payload |
| `400 Bad Request` | `restaurant_id` is missing or not an integer |
| `404 Not Found` | No orders recorded yet for this restaurant |
| `500 Internal Server Error` | Query failure |

#### `GET /health`: returns `200 healthy`
#### `GET /metrics`: Prometheus metrics

### CDC Worker: `http://localhost:8082`

#### `GET /reconciliation`

```json
{
  "checked_at": "2026-10-31T07:28:43Z",
  "status": "ok",
  "buckets_checked": 2,
  "oltp_orders": 19648,
  "olap_orders": 19648,
  "oltp_revenue_paise": 1567887000,
  "olap_revenue_paise": 1567887000,
  "pending_outbox_events": 0,
  "dead_letter_events": 0,
  "mismatches": []
}
```

`status` is `ok` when everything matches, `lagging` when buckets differ but events are still pending (expected under load), and `mismatch` when buckets differ with nothing left to sync (this needs investigation). Each entry in `mismatches` lists the `date_key`, the `restaurant_id` and both sides' counts and revenue.

#### `GET /health`: returns `200 healthy`
#### `GET /metrics`: Prometheus metrics

---

## Observability

Prometheus runs at **http://localhost:9090** and scrapes all three services every 5 seconds.

| Metric | Type | Service | Labels |
|---|---|---|---|
| `http_requests_total` | Counter | order, analytics | `method`, `handler`, `status` |
| `http_request_duration_seconds` | Histogram | order, analytics | `method`, `handler` |
| `orders_created_total` | Counter | order | |
| `orders_idempotent_replays_total` | Counter | order | |
| `db_query_duration_seconds` | Histogram | order | `operation` (`select_item_price`, `insert_order`, `insert_order_item`, `select_idempotency_key`, `insert_idempotency_key`) |
| `analytics_query_duration_seconds` | Histogram | analytics | `query_type` |
| `cdc_events_processed_total` | Counter | cdc-worker | `event_type` |
| `cdc_sync_failures_total` | Counter | cdc-worker | `event_type`, `reason` |
| `cdc_sync_duration_seconds` | Histogram | cdc-worker | `event_type` |
| `cdc_sync_retries_total` | Counter | cdc-worker | |
| `cdc_replication_lag_seconds` | Gauge | cdc-worker | |
| `cdc_outbox_pending_events` | Gauge | cdc-worker | |
| `cdc_outbox_dead_letter_events` | Gauge | cdc-worker | |
| `reconciliation_mismatches` | Gauge | cdc-worker | |
| `reconciliation_last_run_timestamp_seconds` | Gauge | cdc-worker | |

**Useful PromQL**

```promql
# Order API p95 latency
histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{job="order-service"}[1m])))

# Orders per second, and the share that were idempotent retries
rate(orders_created_total[1m])
rate(orders_idempotent_replays_total[1m]) / (rate(orders_created_total[1m]) + rate(orders_idempotent_replays_total[1m]))

# Pipeline health: backlog, freshness, correctness
cdc_outbox_pending_events
cdc_replication_lag_seconds
reconciliation_mismatches > 0 and cdc_outbox_pending_events == 0   # alert condition: a real mismatch
```

---

## Getting Started

### Prerequisites

- **Docker Desktop** (or Docker Engine with Compose v2). This is the only hard requirement: migrations and `psql` run inside containers.
- **GNU Make.** It ships with macOS and Linux. On Windows: `winget install ezwinports.make`.
- [k6](https://k6.io/docs/get-started/installation/) (optional, for load tests; it can also run in Docker).

> **Windows 11 Home:** Docker Desktop runs its engine on WSL 2, because Home has no Hyper-V. Run `wsl --install --no-distribution` once as administrator, make sure virtualization is enabled in BIOS/UEFI, then reboot. You don't need a Linux distro or a WSL shell. Every command below works from PowerShell or Git Bash.

### 1. Start the stack

```bash
make up                           # docker compose up -d --build
```

### 2. Create the schemas

```bash
make migrate                      # golang-migrate in a container: OLTP 001–010, OLAP 001–002
```

### 3. Load sample data

```bash
make seed                         # 2 restaurants, 2 customers, 3 menu items
```

### 4. Place an order

```bash
curl -i -X POST http://localhost:8000/orders \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: my-first-order" \
  -d '{"customer_id":1,"restaurant_id":1,"item_id":1,"quantity":2}'
```

Run the same command again. You get `200` with `Idempotent-Replayed: true` and the same `order_id`.

### 5. Watch the CDC worker sync it

```bash
docker logs -f cdc-worker         # "synced order 1"
```

### 6. Query analytics and reconcile

```bash
curl "http://localhost:8081/analytics/dashboard?restaurant_id=1"
curl "http://localhost:8082/reconciliation"
```

### 7. Or use the demo console

Open **http://localhost:3000**. From one page you can:

- **Place orders.** Try the error cases too: a wrong-restaurant item (`422`), an unknown customer (`422`), quantity `0` (`400`), and a retry with the same key (`200` replay).
- **Fire 10 concurrent duplicates** with one `Idempotency-Key` and confirm that exactly one order is created.
- **Run a load burst** and watch the outbox backlog and replication lag react.
- **Query the analytics dashboard** for a restaurant.
- **Watch reconciliation** move between `ok` and `lagging` in real time.
- **See live metrics** pulled from Prometheus, with 2-minute trend lines.
- **Read the request log**, which records every call with its status and latency.

The console is static HTML, CSS and JavaScript with no framework and no build step ([services/demo-ui/](services/demo-ui/)). nginx serves it and also acts as a reverse proxy: `/api/order/*`, `/api/analytics/*`, `/api/worker/*` and `/api/prometheus/*` are forwarded to each service. The browser therefore talks to a single origin, and the Go services need no CORS configuration.

**Reliability demo in the console:**

1. Run `docker stop cdc-worker`. The health pill turns red.
2. Place a few orders. The backlog tile climbs and reconciliation shows `lagging`.
3. Run `docker start cdc-worker`. The backlog drains and reconciliation returns to `ok`.

### Service Ports

| Component | URL |
|---|---|
| Order Service | http://localhost:8000 |
| Analytics Service | http://localhost:8081 |
| CDC Worker | http://localhost:8082 (`/metrics`, `/health`, `/reconciliation`) |
| **Demo console** | **http://localhost:3000** |
| Prometheus | http://localhost:9090 |
| OLTP Postgres | `postgres://postgres:postgres@localhost:5432/orders` |
| OLAP Postgres | `postgres://postgres:postgres@localhost:5433/analytics` |

### Tear down

```bash
docker compose down               # add -v to also delete database volumes
```

---

## Reliability Demo

This shows that the pipeline loses nothing when a component fails. Run it in Git Bash on Windows, or in any shell on macOS or Linux.

```bash
# 1. Stop the CDC worker
docker stop cdc-worker

# 2. Place 50 orders while it is down
for i in $(seq 50); do
  curl -s -o /dev/null -X POST localhost:8000/orders -H 'Content-Type: application/json' \
    -H "Idempotency-Key: down-$i" -d '{"customer_id":1,"restaurant_id":1,"item_id":1,"quantity":1}'
done
docker compose exec oltp-db psql -U postgres -d orders \
  -c "SELECT COUNT(*) FROM order_outbox WHERE processed_at IS NULL"   # 50 waiting

# 3. Restart it: the backlog drains automatically
docker start cdc-worker && sleep 5
curl localhost:8082/reconciliation    # "status":"ok", "mismatches":[]
```

**Verified results:**

| Scenario | Outcome |
|---|---|
| Worker stopped, 50 orders placed, worker restarted | 50 events waited in the outbox. All synced within seconds of restart, and reconciliation reported `ok` with 0 mismatches. |
| OLAP database stopped, order placed, OLAP restarted | The worker retried (`cdc_sync_retries_total` = 2) and the order landed once OLAP was back. Reconciliation reported `ok`. |
| 10 concurrent requests with the same `Idempotency-Key` | 1 × `201` and 9 × `200` replays. Exactly **one** order was written. |
| Key reused with a different body | `422`, and no order was written. |
| Client sends `"price": 1` | Ignored. The order was charged the menu price (₹199.00 × 2 = 39,800 paise). |

---

## Testing

```bash
make test               # unit tests: go vet + go test for all three services; no Docker needed (~1 s)
make test-integration   # unit + integration tests against real PostgreSQL in Docker (~30 s)
```

### Unit tests

The unit tests use only the Go standard library (`testing`, `net/http/httptest`) and are table-driven: each scenario is one row in a table.

| Area | What is covered |
|---|---|
| Order API handler | Every status code: `201` new order, `200` idempotent replay (with the `Idempotent-Replayed` header), `400` for bad JSON, failed validation and over-long keys, `422` for the three domain errors, `500` for unexpected errors, `504` when the deadline passes |
| Order service | The idempotency request hash (stable, sensitive to every field, no ambiguous field boundaries) and the translation of PostgreSQL foreign-key violations into a `422` domain error |
| Analytics API handler | `200`, `400` for a missing or non-numeric `restaurant_id`, `404`, `500`, and the JSON body |
| Reconciliation | The `ok` / `lagging` / `mismatch` decision, revenue-only differences, totals, and deterministic ordering of mismatched buckets |
| Configuration | Defaults, environment overrides, and failing fast on an invalid timeout |

Handlers depend on small interfaces (`OrderCreator`, `DashboardProvider`) instead of concrete services, so tests pass in a fake and need no database. The reconciler's decision logic lives in a pure function, `buildReport`, separate from its SQL queries.

### Integration tests

Integration tests run the real services against real PostgreSQL 16. [testcontainers-go](https://golang.testcontainers.org/) starts a fresh container per test, and the project's own migration files and seed data are applied to it, so the tests use the same schema as production. They are behind the `integration` build tag, so `make test` stays fast and Docker-free.

| Test | What it proves |
|---|---|
| Order writes order, line item and outbox event | The server-side price is stored, and the trigger writes exactly one outbox event in the same transaction |
| **10 concurrent requests with the same `Idempotency-Key`** | Exactly one order and one outbox event exist, and all 10 callers get the same `order_id` |
| Key reused with a different body | Rejected, with no second order |
| Invalid orders | A wrong-restaurant item and an unknown customer leave **no rows** in any table (atomic rollback) |
| Pipeline end to end | Orders placed while the worker is idle wait in the outbox (`lagging`), then one drain produces correct denormalized fact rows and reconciliation reports `ok` with matching revenue |
| **Redelivered event** | An event processed twice (a simulated crash before it was marked processed) still yields one fact row and correct revenue |
| **Retries and dead-lettering** | With OLAP broken, the event's `attempts` climbs to 5 and it is dead-lettered. After OLAP is repaired it stays parked, and reconciliation reports `mismatch` with 1 dead-letter event |

### Continuous integration

[.github/workflows/ci.yml](.github/workflows/ci.yml) runs on every push and on pull requests to `main`, on GitHub-hosted Linux runners:

1. **Test**, once per service in parallel: a `gofmt` check, `go vet`, then unit and integration tests with Go's race detector (`go test -race -tags integration`). The runner has Docker, so testcontainers-go works there too.
2. **Docker build**, once per service and for the demo console, only if the tests passed: every Dockerfile must still build.

Both suites have been checked against deliberately introduced bugs. For example, letting a losing idempotency racer commit its order makes the concurrency test fail with "orders in database = 3, want 1".

---

## Load Testing

| Script | Profile | Thresholds |
|---|---|---|
| [tests/load/order_service_test.js](tests/load/order_service_test.js) | Ramp to 20, then 50, then 100 VUs over 2.5 min (write-heavy). Every request sends an `Idempotency-Key`, and about 10% are retried to check that the replay returns the same order | p95 < 200 ms, p99 < 500 ms, errors < 1% |
| [tests/load/analytics_service_test.js](tests/load/analytics_service_test.js) | Ramp to 10, then 30, then 50 VUs over 2.5 min (read-heavy) | p95 < 150 ms, p99 < 300 ms, errors < 1% |

```bash
k6 run tests/load/order_service_test.js
k6 run tests/load/analytics_service_test.js

# Without installing k6 (Docker Desktop):
docker run --rm -i -e ORDER_SERVICE_URL=http://host.docker.internal:8000 \
  grafana/k6 run - < tests/load/order_service_test.js
```

While the order test runs, watch `cdc_outbox_pending_events` and `cdc_replication_lag_seconds`. When it finishes, call `/reconciliation`.

---

## Benchmark Results

Environment: a single developer laptop, all containers on Docker Desktop (Windows 11).

### k6

| Service | Requests | Throughput | Avg latency | p95 | p99 | Error rate |
|---|---|---|---|---|---|---|
| Order Service | 21,560 (19,594 orders + 1,966 replays) | ~131 orders/s | 10.2 ms | 20.0 ms | 31.7 ms | 0.00% |
| Analytics Service | TBD | TBD | TBD | TBD | TBD | TBD |

All 43,120 k6 checks passed, including every idempotent-replay check.

### CDC Pipeline Under Load

| Metric | Value |
|---|---|
| Orders reconciled after the run | 19,648 in both OLTP and OLAP |
| Revenue reconciled | 1,567,887,000 paise (₹1,56,78,870.00) on both sides |
| Dead-lettered events | 0 |
| Backlog at end of peak | about 1,100 events (`lagging`), drained in under 20 s to `ok` |

A single sequential worker falls slightly behind at the peak of about 130 orders/s, then catches up. See [Future Enhancements](#future-enhancements) for batching and parallelism.

### Analytics Query

```sql
EXPLAIN ANALYZE
SELECT restaurant_name, COUNT(order_id), SUM(total_order_amount), AVG(total_order_amount)
FROM fact_order_sales
WHERE restaurant_id = 1
GROUP BY restaurant_name;
```

| Metric | Value |
|---|---|
| Execution time | TBD |
| Plan | TBD (for example, Index Only Scan on `idx_fact_restaurant_analytics`) |

---

## Project Structure

```text
food_delivery_Analytics_Platform/
├── services/
│   ├── order-service/            # Transactional write API (port 8000)
│   │   ├── cmd/server/           # main: wiring, router, metrics
│   │   └── internal/
│   │       ├── config/           # Reads settings from environment variables
│   │       ├── handler/          # HTTP handlers (orders, health), status-code mapping
│   │       ├── middleware/       # Prometheus RED middleware
│   │       ├── metrics/          # Metric definitions
│   │       ├── model/            # Request/response DTOs (money in paise)
│   │       ├── repository/       # SQL: pricing, orders, idempotency keys
│   │       ├── service/          # Transaction + idempotency orchestration
│   │       └── validator/        # Shared validator instance
│   ├── cdc-worker/               # Outbox processor, OLAP loader, reconciler (port 8082)
│   │   ├── cmd/worker/           # main: wiring, HTTP endpoints, graceful shutdown
│   │   └── internal/
│   │       ├── consumer/         # LISTEN/NOTIFY wake-up listener
│   │       ├── service/          # outbox_processor.go, sync_service.go, reconciler.go
│   │       └── {config,metrics,model}
│   ├── analytics-service/        # Read-only KPI API (port 8081)
│   │   ├── cmd/server/
│   │   └── internal/{config,handler,metrics,middleware,model,repository,service}
│   └── demo-ui/                  # Browser demo console (port 3000): static HTML/JS + nginx reverse proxy
├── database/
│   ├── oltp/
│   │   ├── migrations/           # 001–010: tables, trigger, idempotency keys, outbox
│   │   └── seed/seed.sql
│   └── olap/                     # 001–002: fact table and indexes
├── infra/prometheus/prometheus.yml
├── tests/load/                   # k6 scripts
├── docker-compose.yml            # stack, plus a `migrate` tools-profile runner
├── .github/workflows/ci.yml       # CI: gofmt, vet, tests with -race, Docker builds
└── Makefile                      # up, migrate, seed, psql, test, test-integration …
```

---

## Key Engineering Decisions

| Decision | Why | Trade-off |
|---|---|---|
| **Separate OLTP and OLAP databases** | Reporting queries can never lock or slow down order writes. | Analytics are eventually consistent (lag is measured and exported). |
| **Transactional outbox written by a trigger** | The event is atomic with the order, no code path can skip it, and events survive worker downtime. | One extra row per order, plus a table that needs periodic cleanup. |
| **NOTIFY as a wake-up signal, not as the transport** | Gives near-instant latency without relying on NOTIFY's at-most-once delivery. A 5 s poll is the safety net. | The worker always queries the outbox, even if a notification was spurious. |
| **`FOR UPDATE SKIP LOCKED` batch claiming** | Lets several worker replicas run without coordination or double-processing. | A batch holds row locks while it syncs. |
| **At-least-once delivery plus an idempotent upsert** | Simpler and more robust than distributed exactly-once, with the same result in the fact table. | The sink must stay idempotent (it uses a unique `order_id`). |
| **Idempotency key stored in the order transaction** | The unique index settles races, so there is no separate lock service, and a crash can never leave a key without its order. | Losing racers do a little wasted work before rolling back. |
| **Server-side pricing** | Clients cannot under-pay by tampering with the request. | One extra indexed read per order. |
| **Integer paise in Go, `NUMERIC` in PostgreSQL** | Exact arithmetic end to end. Money never passes through a float. | `÷100` and `×100` conversions at the SQL boundary. |
| **Reconciliation per (day, restaurant)** | Finds *where* a discrepancy is, not just that one exists. This is a standard finance-ops control. | Full aggregate scans. These should be windowed at scale. |
| **Worker re-reads from source instead of trusting the payload** | The fact row always reflects committed state, including line items. | One extra OLTP read per event. |
| **Denormalized fact table at order grain** | Dashboards become single-table aggregations with index-only scans. | Restaurant and customer renames are not propagated retroactively. |

---

## Known Limitations

These are documented on purpose. Each one maps to an item in [Future Enhancements](#future-enhancements).

- **Inserts only:** the trigger fires on `INSERT`, so later status changes (cancellations, refunds) are not propagated.
- **Single-item orders:** the request model supports one menu item per order.
- **Sequential sync:** one worker processes events one at a time and lags briefly at peaks of about 130 orders/s (see benchmarks).
- **Unbounded growth:** idempotency keys never expire, and processed outbox rows are never cleaned up.
- **Full-scan reconciliation:** it compares all history on every run instead of a recent window.
- **Local-only credentials:** all settings come from environment variables, but the local stack passes development credentials in plain text through `docker-compose.yml`. A real deployment should inject them from a secret store.
- **Liveness only:** every service has a `/health` liveness check, but there is no readiness probe that pings the database.
- **Plain-text logging** with the standard `log` package.

---

## Future Enhancements

### ✅ Completed

- **Idempotency keys** on `POST /orders`, safe under concurrent retries.
- **Server-side pricing** with item-to-restaurant validation.
- **Exact money:** integer paise end to end.
- **Environment-based configuration** for every service, documented in `.env.example`.
- **Graceful shutdown, HTTP server timeouts and `/health`** on every service.
- **Table-driven unit tests** for handlers, idempotency hashing, reconciliation logic and config (`make test`).
- **Integration tests with testcontainers-go**: concurrent idempotency, atomic rollback, end-to-end outbox sync, redelivery and dead-lettering (`make test-integration`).
- **CI with GitHub Actions**: formatting, vet, all tests with the race detector, and Docker builds on every push.
- **Transactional outbox** with catch-up on startup: at-least-once delivery and zero data loss.
- **Retries with exponential backoff, per-attempt timeouts and dead-lettering.**
- **OLTP ↔ OLAP reconciliation**, exposed as an endpoint and as metrics.
- **CDC lag, backlog and dead-letter metrics.**

### Phase 1: Finance Domain Depth

| # | Enhancement | Why it matters |
|---|---|---|
| 1 | **Order lifecycle state machine**: `PENDING → CONFIRMED → DELIVERED / CANCELLED / REFUNDED`, with outbox events on `UPDATE` | Enables **net revenue** (gross minus refunds and cancellations), which is what finance teams actually report. |
| 2 | **Multi-item orders**: an `items[]` array and a persisted `order_total` | Matches real carts and makes revenue auditable at the source. |
| 3 | **Idempotency key expiry** (for example 24 h TTL) and outbox cleanup jobs | Bounded storage, as in production payment APIs. |

### Phase 2: Engineering Hygiene (highest hiring signal)

| # | Enhancement | Why it matters |
|---|---|---|
| 4 | **Static analysis in CI**: add `golangci-lint` to the existing pipeline (tests, `go vet`, `gofmt` and Docker builds already run on every push) | Catches unchecked errors and common bugs before review. |
| 5 | **Secrets management**: inject database credentials from a secret store instead of `docker-compose.yml` (configuration is already environment-based) | Secure and deployable to any environment. |
| 6 | **Readiness probe**: `/ready` with a DB ping on the HTTP services (graceful shutdown and server timeouts are done) | Accurate orchestration probes and zero-downtime deploys. |
| 7 | **Structured logging** with `log/slog` (JSON) and `request_id` propagation | One order can be traced across services. |

### Phase 3: Analytics Depth and Scale

| # | Enhancement | Why it matters |
|---|---|---|
| 8 | **More analytics endpoints**: daily revenue over a date range (`date_key`), top-N restaurants, GMV by city, AOV trend | Turns the API into a usable BI backend. |
| 9 | **`dim_date` dimension and a daily rollup table** updated by the worker | A proper star schema with constant-time dashboard reads. |
| 10 | **Batched upserts and parallel workers** (multiple replicas are already safe with `SKIP LOCKED`) | Removes the about-130 orders/s lag at peak. |
| 11 | **Grafana dashboards** provisioned through Compose: RPS, p95/p99, outbox backlog, CDC lag, reconciliation status | Visual evidence for the README, with no frontend code. |
| 12 | **Windowed reconciliation** (for example the last 7 days of `date_key`) | Constant cost as history grows. |
| 13 | **OpenAPI 3 spec and Swagger UI** | Self-documenting API contract. |

### Stretch Goals

- **Log-based CDC with Debezium and Kafka** (PostgreSQL logical replication) for replayable streams.
- **Redis caching** for hot dashboard queries, with invalidation from the CDC worker.
- **Monthly partitioning** of `fact_order_sales` by `date_key`.
- **API authentication** (JWT or API keys) and **rate limiting**.
- **Columnar OLAP store** (ClickHouse or DuckDB) as an alternative sink, benchmarked against PostgreSQL.

---

## What This Project Demonstrates

- **Backend engineering in Go:** layered architecture, dependency injection, context deadlines, connection pooling, graceful shutdown.
- **Financial correctness:** idempotent APIs, race-safe deduplication, server-side pricing, exact integer-paise arithmetic.
- **Data engineering fundamentals:** OLTP and OLAP separation, 3NF versus dimensional modeling, CDC, idempotent ETL, index design, reconciliation.
- **Distributed systems reasoning:** the transactional outbox pattern, at-least-once versus exactly-once delivery, `SKIP LOCKED` work queues, retries, backoff and dead-lettering.
- **Observability and performance:** RED metrics, pipeline SLIs (lag, backlog, mismatches), SLA-driven load testing with measured results.
- **Containerization:** multi-stage builds and a health-gated Compose environment.

---

## License

[MIT](LICENSE)
