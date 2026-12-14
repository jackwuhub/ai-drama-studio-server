.PHONY: test vet build web-build check

test:
	go test ./...

vet:
	go vet ./...

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -o bin/api ./cmd/api

web-build:
	cd web && pnpm install --frozen-lockfile && pnpm build

check: test vet build
