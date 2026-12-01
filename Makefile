VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build cli app run test race cover lint vet fmt tidy clean

build: cli app

cli:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/diskmap ./cmd/diskmap

app:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/diskmap-app ./cmd/diskmap-app

run: app
	./bin/diskmap-app

test:
	go test ./...

race:
	go test -race ./...

cover:
	go test -coverprofile=cover.out ./...
	go tool cover -func=cover.out | tail -n 1

vet:
	go vet ./...

fmt:
	gofmt -l -w .

lint:
	golangci-lint run

tidy:
	go mod tidy

clean:
	rm -rf bin cover.out
