# Every target except `test` needs only Docker: migrate and psql run inside
# containers, so nothing else has to be installed on Windows, macOS or Linux.
# `test` runs the Go unit tests and needs a local Go toolchain;
# `test-integration` also needs Docker.

# Stop Git Bash from rewriting container paths like /database into C:/Program Files/Git/database.
export MSYS_NO_PATHCONV=1

OLTP_URL = postgres://postgres:postgres@oltp-db:5432/orders?sslmode=disable
OLAP_URL = postgres://postgres:postgres@olap-db:5432/analytics?sslmode=disable

SERVICES = order-service analytics-service cdc-worker

.PHONY: up down logs migrate seed psql analytics test test-integration

up:
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f

migrate:
	docker compose run --rm migrate -path /database/oltp/migrations -database "$(OLTP_URL)" up
	docker compose run --rm migrate -path /database/olap -database "$(OLAP_URL)" up

seed:
	docker compose exec -T oltp-db psql -U postgres -d orders -f /seed/seed.sql

psql:
	docker compose exec oltp-db psql -U postgres -d orders

analytics:
	docker compose exec olap-db psql -U postgres -d analytics

# Unit tests need a local Go toolchain (not Docker) and no running databases.
test:
	@for s in $(SERVICES); do echo "== $$s"; (cd services/$$s && go vet ./... && go test ./...) || exit 1; done

# Integration tests need local Go AND a running Docker: testcontainers-go starts
# a throwaway PostgreSQL per test. Unit tests run too, since the tag adds files.
test-integration:
	@for s in order-service cdc-worker; do echo "== $$s"; (cd services/$$s && go vet -tags integration ./... && go test -tags integration ./...) || exit 1; done
