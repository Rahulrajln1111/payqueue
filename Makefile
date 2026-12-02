SHELL := /bin/bash

# Load .env if present (KEY=value lines, no spaces around =).
ifneq (,$(wildcard .env))
include .env
export
endif

PG_BIN      ?= /usr/lib/postgresql/18/bin
PGDATA      ?= .dev/pgdata
PGPORT      ?= 5432
REDIS_PORT  ?= 6379
DATABASE_URL ?= postgres://busqueue:busqueue@localhost:5432/busqueue?sslmode=disable
REDIS_ADDR  ?= localhost:6379
JWT_SECRET  ?= dev-only-secret-change-me-32-characters-long
PAYMENT_GATEWAY ?= mock
MOCK_GATEWAY_URL ?= http://127.0.0.1:8081
MOCK_WEBHOOK_SECRET ?= whsec_mock_dev_secret_change_me
MOCK_GATEWAY_KEY_ID ?= rzp_test_mock_key
MOCK_GATEWAY_KEY_SECRET ?= mock_secret_key_dev
STATIC_DIR  ?= ../frontend/dist
DEV_MODE    ?= true

export DATABASE_URL REDIS_ADDR JWT_SECRET PAYMENT_GATEWAY MOCK_GATEWAY_URL
export MOCK_WEBHOOK_SECRET MOCK_GATEWAY_KEY_ID MOCK_GATEWAY_KEY_SECRET STATIC_DIR DEV_MODE

.PHONY: help install infra-up infra-down seed api gateway web build test sim reset docker-up docker-down

help:
	@echo "PayQueue · bus booking with a dual payment queue"
	@echo ""
	@echo "  make infra-up    start local PostgreSQL 18 + Redis (data under .dev/)"
	@echo "  make install     install frontend dependencies"
	@echo "  make seed        migrate and load demo inventory + accounts"
	@echo "  make api         run the API on :8080"
	@echo "  make gateway     run the interactive sandbox PSP on :8081"
	@echo "  make web         run the Vite dev server on :5173"
	@echo "  make build       build frontend/dist and backend binaries"
	@echo "  make test        go tests + frontend typecheck"
	@echo "  make sim         run the dual-queue simulation (HLD section 9)"
	@echo "  make docker-up   run the whole stack with docker compose"
	@echo ""
	@echo "Demo accounts: rider@payqueue.dev / Rider@12345 · admin@payqueue.dev / Admin@12345"

install:
	cd frontend && npm install --no-audit --no-fund

infra-up:
	@mkdir -p .dev/redis
	@if [ ! -d $(PGDATA) ]; then \
		$(PG_BIN)/initdb -D $(PGDATA) -U postgres --auth=trust --encoding=UTF8 >/dev/null; \
	fi
	@$(PG_BIN)/pg_ctl -D $(PGDATA) -l .dev/postgres.log \
		-o "-p $(PGPORT) -h 127.0.0.1 -k /tmp" start >/dev/null 2>&1 || true
	@sleep 1
	@psql -h 127.0.0.1 -p $(PGPORT) -U postgres -d postgres -tAc \
		"SELECT 1 FROM pg_roles WHERE rolname='busqueue'" | grep -q 1 || \
		psql -h 127.0.0.1 -p $(PGPORT) -U postgres -d postgres -c \
		"CREATE ROLE busqueue CREATEDB LOGIN PASSWORD 'busqueue'"
	@psql -h 127.0.0.1 -p $(PGPORT) -U postgres -d postgres -tAc \
		"SELECT 1 FROM pg_database WHERE datname='busqueue'" | grep -q 1 || \
		createdb -h 127.0.0.1 -p $(PGPORT) -U postgres -O busqueue busqueue
	@redis-cli -p $(REDIS_PORT) ping >/dev/null 2>&1 || \
		redis-server --daemonize yes --port $(REDIS_PORT) --dir "$(PWD)/.dev/redis" \
		--appendonly yes --save ""
	@echo "postgres and redis are up"

infra-down:
	@$(PG_BIN)/pg_ctl -D $(PGDATA) stop >/dev/null 2>&1 || true
	@redis-cli -p $(REDIS_PORT) shutdown nosave >/dev/null 2>&1 || true
	@echo "infra stopped"

seed:
	cd backend && go run ./cmd/seed

api:
	cd backend && go run ./cmd/server

gateway:
	cd backend && MOCKGW_ADDR=:8081 MOCKGW_API_URL=http://127.0.0.1:8080 \
		MOCKGW_WEBHOOK_SECRET=$(MOCK_WEBHOOK_SECRET) \
		MOCKGW_KEY_ID=$(MOCK_GATEWAY_KEY_ID) MOCKGW_KEY_SECRET=$(MOCK_GATEWAY_KEY_SECRET) \
		go run ./cmd/mockgw

web:
	cd frontend && npm run dev

build:
	cd frontend && npm run build
	cd backend && go build -o bin/server ./cmd/server \
		&& go build -o bin/mockgw ./cmd/mockgw \
		&& go build -o bin/seed ./cmd/seed \
		&& go build -o bin/simulate ./cmd/simulate

test:
	cd backend && go vet ./... && go test -race ./...
	cd frontend && npm run typecheck

sim:
	cd backend && go run ./cmd/simulate -seats 1000 -users 50000 -p 0.8 -ttl 300

reset:
	psql "$(DATABASE_URL)" -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public;" >/dev/null
	redis-cli -p $(REDIS_PORT) FLUSHDB >/dev/null
	@echo "database and redis wiped; run make seed"

docker-up:
	docker compose up --build

docker-down:
	docker compose down -v
