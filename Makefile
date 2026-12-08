.PHONY: build run check test test-race vet fmt tidy clean \
        docker-build docker-up docker-down docker-db docker-tidy docker-test docker-vet

BINARY_NAME=crossdb
GO_IMAGE=golang:1.26-alpine

# --- Native (Without Docker) ---
build:
	go build -o $(BINARY_NAME) ./cmd/crossdb

run:
	go run ./cmd/crossdb -config config/databases.yaml

check:
	go run ./cmd/crossdb -config config/databases.yaml -check

test:
	go test -v ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

tidy:
	go mod tidy

clean:
	rm -f $(BINARY_NAME) $(BINARY_NAME).exe

# --- Docker (No Local Go Required) ---
docker-build:
	docker compose build

docker-up:
	docker compose up --build

docker-down:
	docker compose down -v

docker-db:
	docker compose up -d postgres

docker-tidy:
	docker run --rm -v "$(PWD):/src" -w /src $(GO_IMAGE) go mod tidy

docker-test:
	docker run --rm -v "$(PWD):/src" -w /src $(GO_IMAGE) go test -v ./...

docker-vet:
	docker run --rm -v "$(PWD):/src" -w /src $(GO_IMAGE) go vet ./...
