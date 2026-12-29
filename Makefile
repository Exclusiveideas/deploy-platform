.PHONY: web build test lint run

# The pages. Run this before build, because build packs them into the app.
web:
	cd web && npm ci && npm run build

build:
	go build -o bin/ ./cmd/...

# Needs Docker, because the tests build and run real projects.
test:
	go test -race ./...

lint:
	golangci-lint run

# Try it on your own computer, at http://localhost:8080
run: web build
	PASSWORD=local-password WEBHOOK_SECRET=local-secret-123 ./bin/app
