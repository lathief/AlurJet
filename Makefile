.PHONY: fmt lint test test-race test-integration build up down clean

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

build:
	go build -o bin/alurjet ./cmd/alurjet
	go build -o bin/mockapi ./cmd/mockapi

up:
	docker compose up --build -d

down:
	docker compose down

clean:
	rm -rf bin/
