BINARY := bin/shortlink

.PHONY: build run test test-redis bench vet fmt cover clean

build:
	go build -o $(BINARY) ./cmd/shortlink

run:
	go run ./cmd/shortlink

test:
	go test -race ./...

# Requires a running Redis, e.g. `docker compose up -d redis`.
test-redis:
	REDIS_URL=$${REDIS_URL:-redis://localhost:6379/15} go test -race -run Redis -v ./internal/store/

bench:
	go test -run=^$$ -bench=. -benchmem ./internal/ratelimit/

vet:
	go vet ./...

fmt:
	gofmt -s -w .

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

clean:
	rm -rf bin coverage.out
