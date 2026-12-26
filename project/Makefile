.PHONY: deploy-user deploy-admin deploy-website website-build test test-deploy vet build web-build check migrate package deploy deploy-api deploy-web smoke dev-api

test:
	go test ./...

test-deploy:
	python3 -B -m unittest discover -s scripts -p test_deploy.py

vet:
	go vet ./...

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -o bin/api ./cmd/api

web-build:
	cd web && pnpm install --frozen-lockfile && pnpm build

check: test test-deploy vet build

migrate:
	@set -a; . ./config/app.local.env || exit $$?; set +a; exec go run ./cmd/migrate

# Local environment only; the watcher never runs database migrations.
dev-api:
	@set -a; . ./config/app.local.env || exit $$?; set +a; exec python3 scripts/dev_api.py

# 本地生成 Linux 发布包，不连接服务器。
package:
	python3 scripts/deploy.py package

# 先推送同名 Git 标签，详见发布与运维手册。
deploy deploy-api deploy-web:
	python3 scripts/deploy.py $@ --version "$(VERSION)"

smoke:
	python3 scripts/deploy.py smoke

# Independent frontend and public website releases. VERSION follows the same Git tag rule.
deploy-user deploy-admin deploy-website:
	python3 scripts/deploy_partial.py $(patsubst deploy-%,%,$@) --version "$(VERSION)"

website-build:
	python3 scripts/build_website.py --output bin/website
