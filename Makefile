VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test lint vet cross clean

build:
	go build -ldflags "$(LDFLAGS)" -o bin/s3stat ./cmd/s3stat

test:
	go test -race -cover ./...

vet:
	go vet ./...

lint:
	golangci-lint run

# Smoke-check that every release target compiles.
cross:
	GOOS=linux   GOARCH=amd64 go build -o /dev/null ./cmd/s3stat
	GOOS=linux   GOARCH=arm64 go build -o /dev/null ./cmd/s3stat
	GOOS=darwin  GOARCH=arm64 go build -o /dev/null ./cmd/s3stat
	GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/s3stat

clean:
	rm -rf bin dist
