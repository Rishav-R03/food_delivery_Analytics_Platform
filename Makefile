# Every target needs only Docker: migrate and psql run inside containers,
# so nothing else has to be installed on Windows, macOS or Linux.

# Stop Git Bash from rewriting container paths like /database into C:/Program Files/Git/database.
export MSYS_NO_PATHCONV=1

OLTP_URL = postgres://postgres:postgres@oltp-db:5432/orders?sslmode=disable
OLAP_URL = postgres://postgres:postgres@olap-db:5432/analytics?sslmode=disable

.PHONY: up down logs migrate seed psql analytics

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
