#!/usr/bin/env bash
# 后端容器入口：迁移 → 启动 worker、nginx、api。
#
# 四个进程同容器运行，因此 api 与 worker 走回环通信，
# nginx 转发到 api 也走回环，后端来源校验才会信任 X-Forwarded-Host。
set -euo pipefail

log() { printf '[entrypoint] %s\n' "$*"; }

# 迁移：数据库已最新时会输出「数据库已是最新」，两种情况都算成功，
# 因此只按退出码判断，不匹配日志文本。
migrate_ok=0
for i in $(seq 1 30); do
  if /app/migrate; then
    migrate_ok=1
    break
  fi
  log "迁移失败，第 ${i} 次重试"
  sleep 2
done

if [ "${migrate_ok}" -ne 1 ]; then
  log "迁移未成功，容器退出"
  exit 1
fi

# 先起 worker 与 nginx，最后前台运行 api
/app/worker &
WORKER_PID=$!

nginx -g 'daemon off;' &
NGINX_PID=$!

/app/api &
API_PID=$!

log "已启动 api=${API_PID} worker=${WORKER_PID} nginx=${NGINX_PID}"

# 任一进程退出即整体退出，避免容器假活
shutdown() {
  log "收到退出信号，停止全部进程"
  kill "${API_PID}" "${WORKER_PID}" "${NGINX_PID}" 2>/dev/null || true
  wait 2>/dev/null || true
  exit 0
}
trap shutdown TERM INT

wait -n "${API_PID}" "${WORKER_PID}" "${NGINX_PID}"
log "有子进程退出，容器结束"
shutdown
