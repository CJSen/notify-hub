# notify-hub 构建 / 测试入口
# 交叉编译细节统一委托给 build.sh，避免两套逻辑漂移
APP       := notify-hub
VERSION   ?=
ARCHS     ?= amd64 arm64
JOBS      ?=
OUT       ?=
TEST_ADDR ?= 127.0.0.1:18080
TEST_DATA ?= ./nh-test

BUILD_SH   := ./build.sh
VERSION_ENV := $(if $(VERSION),VERSION=$(VERSION))
OUT_OPT     := $(if $(OUT),-o $(OUT))
JOBS_OPT    := $(if $(JOBS),-j $(JOBS))

.DEFAULT_GOAL := help

.PHONY: help all mac linux win build generate test test-serve vet clean

help: ## 显示本帮助
	@echo "用法: make <target> [ARCHS=\"amd64 arm64\"] [VERSION=v1.2.0] [JOBS=4] [OUT=dist]"
	@echo ""
	@grep -E '^[a-zA-Z0-9_-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'
	@echo ""
	@echo "示例: make mac / make linux ARCHS=arm64 / make win JOBS=2 / make all VERSION=v1.2.0"

all: ## 编译全部 6 个平台（win/linux/mac × amd64/arm64）
	@$(VERSION_ENV) $(BUILD_SH) $(OUT_OPT) $(JOBS_OPT) $(foreach a,$(ARCHS),-p darwin/$(a)) $(foreach a,$(ARCHS),-p linux/$(a)) $(foreach a,$(ARCHS),-p windows/$(a))

mac: ## 编译 macOS（默认 amd64+arm64）
	@$(VERSION_ENV) $(BUILD_SH) $(OUT_OPT) $(JOBS_OPT) $(foreach a,$(ARCHS),-p darwin/$(a))

linux: ## 编译 Linux（默认 amd64+arm64）
	@$(VERSION_ENV) $(BUILD_SH) $(OUT_OPT) $(JOBS_OPT) $(foreach a,$(ARCHS),-p linux/$(a))

win: ## 编译 Windows（默认 amd64+arm64）
	@$(VERSION_ENV) $(BUILD_SH) $(OUT_OPT) $(JOBS_OPT) $(foreach a,$(ARCHS),-p windows/$(a))

build: ## 仅编译本机平台到 ./notify-hub
	go build -trimpath -ldflags "-s -w" -o $(APP) ./cmd/$(APP)

generate: ## 重新生成 provider 注册代码
	go generate ./internal/provider/...

test: generate build ## 生成 → 编译 → 拉起 serve 做 /healthz 与 /readyz 探活（自动退出）
	@echo "==> NH_DATA_DIR=$(TEST_DATA) NH_LISTEN=$(TEST_ADDR) ./$(APP) serve"
	@rm -f /tmp/nh-test.log
	@NH_DATA_DIR=$(TEST_DATA) NH_LISTEN=$(TEST_ADDR) ./$(APP) serve >/tmp/nh-test.log 2>&1 & \
	pid=$$!; \
	trap 'kill $$pid 2>/dev/null' EXIT INT TERM; \
	ok=""; \
	for i in $$(seq 1 50); do \
	if curl -fsS --noproxy '*' -o /dev/null "http://$(TEST_ADDR)/readyz" 2>/dev/null; then ok=1; break; fi; \
	if ! kill -0 $$pid 2>/dev/null; then echo "✗ 进程已退出"; sed 's/^/    /' /tmp/nh-test.log; exit 1; fi; \
	sleep 0.2; \
	done; \
	if [ -z "$$ok" ]; then echo "✗ /readyz 10s 内未就绪"; sed 's/^/    /' /tmp/nh-test.log; exit 1; fi; \
	echo "✓ /readyz 就绪"; \
	echo "✓ /healthz: $$(curl -fsS --noproxy '*' http://$(TEST_ADDR)/healthz)"; \
	kill $$pid 2>/dev/null; wait $$pid 2>/dev/null; \
	echo "✅ 启动自检通过（日志 /tmp/nh-test.log）"

test-serve: generate build ## 生成 → 编译 → 前台常驻运行 serve（Ctrl-C 退出）
	@echo "==> NH_DATA_DIR=$(TEST_DATA) ./$(APP) serve"
	@NH_DATA_DIR=$(TEST_DATA) ./$(APP) serve

vet: ## go vet 静态检查
	go vet ./...

clean: ## 清理编译产物（不动 nh-test 数据）
	rm -rf dist
	rm -f $(APP)
	@echo "已清理 dist/ 与 ./$(APP)"
