.PHONY: fmt lint test build run docker smoke

fmt:
	gofmt -w .

lint:
	go vet ./...
	@command -v golangci-lint >/dev/null && golangci-lint run || echo "(golangci-lint not installed, skipping)"

test:
	go test ./...

build:
	mkdir -p bin
	go build -o bin/evcc-cos ./server

run:
	go run ./server

# smoke boots the built server and verifies that the API responds with the
# documented JSON envelope. Intended for CI.
smoke: build
	@bash scripts/smoke.sh

docker:
	docker build -t evcc-cos .
