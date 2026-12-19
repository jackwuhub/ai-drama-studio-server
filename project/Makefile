.PHONY: test vet build web-build check migrate deploy dev-api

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

migrate:
	go run ./cmd/migrate

# Local trusted environment file; the watcher never runs database migrations.
dev-api:
	@set -a; . ./config/app.env || exit $$?; set +a; exec python3 scripts/dev_api.py

# 从项目根目录执行：make deploy（首次部署需先完成服务器准备）。
deploy:
	python3 scripts/deploy.py
