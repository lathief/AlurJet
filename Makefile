.PHONY: init fmt lint test test-race test-integration docs-check build up down demo benchmark clean

init:
	@bash scripts/init-env.sh

fmt:
	gofmt -s -w .

lint:
	golangci-lint run ./...

test:
	go test ./... -count=1

test-race:
	go test -race ./... -count=1

test-integration:
	@docker compose -p alurjet-test -f docker-compose.test.yml up -d --wait
	@ADDR=$$(docker compose -p alurjet-test -f docker-compose.test.yml port mysql-test 3306); \
	echo "ALURJET_TEST_MYSQL_DSN=alurjet:alurjet_test_password@tcp($$ADDR)/alurjet_test?parseTime=true&loc=UTC&transaction_isolation=%27READ-COMMITTED%27"; \
	ALURJET_TEST_MYSQL_DSN="alurjet:alurjet_test_password@tcp($$ADDR)/alurjet_test?parseTime=true&loc=UTC&transaction_isolation=%27READ-COMMITTED%27" \
	go test -tags=integration ./tests/integration/... -count=1; \
	EXIT_CODE=$$?; \
	docker compose -p alurjet-test -f docker-compose.test.yml down -v; \
	exit $$EXIT_CODE

docs-check:
	go run ./scripts/docscheck

build:
	go build -o bin/alurjet ./cmd/alurjet
	go build -o bin/mockapi ./cmd/mockapi

up:
	docker compose up --build -d

down:
	docker compose down

demo:
	@bash scripts/demo.sh

benchmark:
	@if [ ! -f .env ]; then echo "Missing .env. Run 'make init' first." >&2; exit 1; fi
	@WEBHOOK_TOKEN=$$(sed -n 's/^ALURJET_WEBHOOK_TOKENS_JSON=.*order-to-api"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' .env); \
	if [ -z "$$WEBHOOK_TOKEN" ]; then echo "Failed to parse order-to-api token from .env" >&2; exit 1; fi; \
	docker run --rm --network alurjet_default \
		-v "$$PWD/benchmarks:/benchmarks:ro" \
		-e ALURJET_BASE_URL=http://api:8080 \
		-e ALURJET_FLOW_SLUG=order-to-api \
		-e "ALURJET_WEBHOOK_TOKEN=$$WEBHOOK_TOKEN" \
		-e "ALURJET_BENCH_RPS=$${ALURJET_BENCH_RPS:-20}" \
		-e "ALURJET_BENCH_DURATION=$${ALURJET_BENCH_DURATION:-30s}" \
		grafana/k6:0.54.0 run /benchmarks/webhook_ingest.js

clean:
	rm -rf bin/
