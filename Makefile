VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test bench integration lint vet cross clean

build:
	go build -ldflags "$(LDFLAGS)" -o bin/s3stat ./cmd/s3stat

test:
	go test -race -cover ./...

bench:
	go test -run=^$$ -bench=. -benchmem -benchtime=1x ./internal/metrics ./internal/live ./internal/inventory ./internal/cost

integration:
	go test -v -tags=integration ./internal/app

vet:
	go vet ./...

lint:
	golangci-lint run

# Smoke-check that every release target compiles (static, CGO disabled).
cross:
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -o /dev/null ./cmd/s3stat
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -o /dev/null ./cmd/s3stat
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -o /dev/null ./cmd/s3stat
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -o /dev/null ./cmd/s3stat
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/s3stat
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -o /dev/null ./cmd/s3stat

clean:
	rm -rf bin dist
