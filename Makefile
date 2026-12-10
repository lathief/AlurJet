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
	docker compose -p alurjet-test -f docker-compose.test.yml up -d --wait
	go test -tags=integration ./tests/integration/... -count=1
	docker compose -p alurjet-test -f docker-compose.test.yml down -v

build:
	go build -o bin/alurjet ./cmd/alurjet
	go build -o bin/mockapi ./cmd/mockapi

up:
	docker compose up --build -d

down:
	docker compose down

clean:
	rm -rf bin/
