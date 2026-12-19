# 构建阶段：编译 api / migrate / worker / init-password
FROM golang:1.27-alpine AS build

WORKDIR /src

# 先拷贝依赖清单，利用层缓存
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# 纯 Go 依赖（lib/pq、go-sql-driver/mysql、go-redis），关闭 CGO 得到静态二进制
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/init-password ./cmd/init-password

# 使用与数据库同版本的 pg_dump，隔离 Alpine 的动态链接库。
FROM postgres:16-alpine AS pgclient
RUN mkdir /pgclient && cp /usr/local/bin/pg_dump /pgclient/ \
 && ldd /usr/local/bin/pg_dump | awk '$2 == "=>" {print $3}' | xargs -I{} cp -L {} /pgclient/ \
 && cp -L /lib/ld-musl-*.so.1 /pgclient/ \
 && printf '%s\n' '#!/bin/sh' 'exec /opt/pgclient/ld-musl-*.so.1 --library-path /opt/pgclient /opt/pgclient/pg_dump "$@"' > /pg_dump \
 && chmod +x /pg_dump

# 运行阶段：nginx 网关 + Go API + worker 同容器
#
# EasyCaptcha 以 `java CaptchaRenderer.java` 单文件源码方式启动，
# 需要完整 JDK（含 jdk.compiler 与 java.desktop），JRE 不够。
FROM eclipse-temurin:17-jdk-jammy

# fonts-noto-cjk：中文验证码模式需要简体中文字体
# nginx：统一入口，转发到回环的 api 才能通过来源校验
RUN apt-get update \
 && apt-get install -y --no-install-recommends nginx curl ca-certificates fonts-noto-cjk \
 && rm -rf /var/lib/apt/lists/* \
 && fc-cache -f \
 && rm -f /etc/nginx/sites-enabled/default /etc/nginx/conf.d/default.conf

WORKDIR /app

COPY --from=pgclient /pgclient /opt/pgclient
COPY --from=pgclient /pg_dump /usr/local/bin/pg_dump
RUN pg_dump --version
COPY --from=build /out/ /app/
# migrate 默认从相对目录 migrations 读取脚本
COPY migrations /app/migrations
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/entrypoint.sh

# 入口对外只暴露网关端口；api 与内部监听器仅在容器内回环可达
EXPOSE 80

ENTRYPOINT ["/app/entrypoint.sh"]
