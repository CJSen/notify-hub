# syntax=docker/dockerfile:1

# notify-hub 运行镜像：scratch + 单二进制 + CA 证书，无 shell、无包管理器。
# 二进制直接取自 GitHub Release 资产（notify-hub-<version>-linux-<arch>.tar.gz），
# 由 .github/workflows/docker.yml 下载解压后放入 docker-bin/notify-hub-<arch>，
# 镜像内不再重复执行 Go 编译，与 Release 产物字节一致。
#
# 手动构建示例：
#   VERSION=$(tr -d '[:space:]' < VERSION)
#   mkdir -p dl docker-bin
#   gh release download "v${VERSION#v}" --pattern "notify-hub-${VERSION}-linux-*.tar.gz" --dir dl
#   tar -xzf dl/notify-hub-${VERSION}-linux-amd64.tar.gz -C dl
#   tar -xzf dl/notify-hub-${VERSION}-linux-arm64.tar.gz -C dl
#   cp dl/notify-hub-${VERSION}-linux-amd64 docker-bin/notify-hub-amd64
#   cp dl/notify-hub-${VERSION}-linux-arm64 docker-bin/notify-hub-arm64
#   docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION="$VERSION" -t notify-hub:latest .

# 取 CA 证书：渠道推送全部走 HTTPS，scratch 里没有根证书会 x509 校验失败
FROM alpine:3.20 AS certs
RUN apk add --no-cache ca-certificates

FROM scratch

ARG TARGETARCH
ARG VERSION=dev

LABEL org.opencontainers.image.title="notify-hub" \
      org.opencontainers.image.description="自托管通知网关：一次调用，多路投递" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://github.com/CJSen/notify-hub"

COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chmod=0755 docker-bin/notify-hub-${TARGETARCH} /notify-hub

# 数据目录与监听地址：compose 挂 ./data:/data 即可，无须再挂二进制或写 entrypoint
ENV NH_DATA_DIR=/data \
    NH_LISTEN=0.0.0.0:8080

WORKDIR /
VOLUME ["/data"]
EXPOSE 8080

ENTRYPOINT ["/notify-hub"]
# 不带参数也等价，显式写出便于 `docker run <image> version` 之类覆盖
CMD ["serve"]
