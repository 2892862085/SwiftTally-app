# 构建阶段
FROM node:22-alpine AS build

WORKDIR /app

COPY package.json package-lock.json ./
RUN npm ci

COPY . .

# next.config.ts 的 rewrites 在构建期固化，SWIFTTALLY_API 必须作为构建参数传入。
# 网关已接管 /api/v1、/mcp、/storage 的转发，这里的值只是兜底。
ARG SWIFTTALLY_API=http://api:8080
ENV SWIFTTALLY_API=$SWIFTTALLY_API
ENV ST_STANDALONE=1
ENV NEXT_TELEMETRY_DISABLED=1

RUN npm run build

# 运行阶段
FROM node:22-alpine AS run

WORKDIR /app

ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1

ENV HOSTNAME=0.0.0.0
ENV PORT=3000
COPY --from=build --chown=node:node /app/.next/standalone ./
COPY --from=build --chown=node:node /app/.next/static ./.next/static
COPY --from=build --chown=node:node /app/public ./public
USER node
EXPOSE 3000
CMD ["node", "server.js"]
