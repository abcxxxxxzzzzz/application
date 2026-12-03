# ============================================================
# Enterprise Admin — 单文件二进制构建
#
#   make            # 当前平台构建
#   make build      # 同上
#   make linux      # Linux amd64 + arm64
#   make windows    # Windows amd64
#   make darwin     # macOS arm64 + amd64
#   make all        # 全平台
#   make run        # 本地开发运行（读磁盘模板）
#   make dev        # 开发模式（ASSETS_FROM_DISK=1）
#   make tidy       # go mod tidy
#   make clean      # 清理 bin/
#
# 说明：
#   - CGO_ENABLED=0 产出**完全静态**的单文件二进制，不依赖 glibc
#   - -trimpath 去掉本机路径，便于复现构建
#   - -s -w 去掉符号表与调试信息，体积更小
#   - 模板与静态资源已通过 go:embed 打进二进制（见 embed.go）
# ============================================================

APP      := enterprise-admin
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)
BUILDFLAGS := -trimpath

.PHONY: all build linux windows darwin run dev tidy clean help

all: build

help:
	@echo "make build    当前平台构建"
	@echo "make linux    Linux amd64 + arm64"
	@echo "make windows  Windows amd64"
	@echo "make darwin   macOS arm64 + amd64"
	@echo "make all      全平台"
	@echo "make dev      开发模式（读取磁盘 templates/static）"
	@echo "make clean    清理 bin/"

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build $(BUILDFLAGS) -ldflags "$(LDFLAGS)" -o bin/$(APP) .
	@echo "→ bin/$(APP)  (version=$(VERSION))"
	@ls -lh bin/$(APP) | awk '{print "   体积:", $$5}'

linux:
	@mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(BUILDFLAGS) -ldflags "$(LDFLAGS)" -o bin/$(APP)-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(BUILDFLAGS) -ldflags "$(LDFLAGS)" -o bin/$(APP)-linux-arm64 .
	@ls -lh bin/$(APP)-linux-* | awk '{print "  ", $$9, $$5}'

windows:
	@mkdir -p bin
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(BUILDFLAGS) -ldflags "$(LDFLAGS)" -o bin/$(APP)-windows-amd64.exe .
	@ls -lh bin/$(APP)-windows-amd64.exe | awk '{print "  ", $$9, $$5}'

darwin:
	@mkdir -p bin
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build $(BUILDFLAGS) -ldflags "$(LDFLAGS)" -o bin/$(APP)-darwin-arm64 .
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build $(BUILDFLAGS) -ldflags "$(LDFLAGS)" -o bin/$(APP)-darwin-amd64 .
	@ls -lh bin/$(APP)-darwin-* | awk '{print "  ", $$9, $$5}'

all: linux windows darwin

# 开发：默认读磁盘模板（改完刷新即可，不用重编译）
dev:
	ASSETS_FROM_DISK=1 go run .

# 本地运行（内嵌资源，验证单文件行为）
run:
	go run .

tidy:
	go mod tidy

clean:
	rm -rf bin
