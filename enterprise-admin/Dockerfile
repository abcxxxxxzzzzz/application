# syntax=docker/dockerfile:1
# ============================================================
# Enterprise Admin — 从源码构建镜像（推荐）
#
#   docker compose up -d --build
#
# 模板与静态资源已通过 go:embed 打进二进制，运行阶段只需要一个可执行文件。
# ============================================================

# ---------- 构建阶段 ----------
FROM golang:1.22-alpine AS builder

WORKDIR /src

# 国内构建加速；海外机器可用 --build-arg GOPROXY=https://proxy.golang.org,direct
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY} \
    GOSUMDB=off \
    GOFLAGS=-mod=mod \
    CGO_ENABLED=0 \
    GOOS=linux

# 先拷依赖清单，命中缓存后改代码不用重新拉依赖
COPY go.mod ./
RUN go mod download || true

COPY . .

ARG VERSION=dev
ARG TARGETARCH
RUN go mod tidy && \
    GOARCH=${TARGETARCH:-amd64} go build \
      -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/enterprise-admin .

# ---------- 运行阶段 ----------
FROM alpine:3.20

# ca-certificates：Telegram / SSL 证书检测等出站 HTTPS 需要
# tzdata：让 TZ=Asia/Shanghai 生效（事件提醒的倒计时依赖本地时区）
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S app && adduser -S -G app app

WORKDIR /app

COPY --from=builder /out/enterprise-admin /app/enterprise-admin

# 运行期只写日志目录，其余全部在二进制内
RUN mkdir -p /app/logs && chown -R app:app /app

USER app

ENV TZ=Asia/Shanghai \
    APP_PORT=8080 \
    TASK_LOG_DIR=/app/logs

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=15s --retries=3 \
  CMD wget -q --spider http://127.0.0.1:8080/login || exit 1

ENTRYPOINT ["/app/enterprise-admin"]
