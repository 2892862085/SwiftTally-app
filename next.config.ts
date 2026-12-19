import type { NextConfig } from 'next'

// 契约要求站内会话用同域 Cookie，因此开发环境把 /api/v1、/mcp、/storage 反向代理到 Go。
// 生产由网关做同样的事，这里只是让本地联调与生产同构。
const backend = process.env.SWIFTTALLY_API || 'http://127.0.0.1:8080'
const config: NextConfig = {
  output: process.env.ST_STANDALONE === '1' ? 'standalone' : undefined,
  devIndicators: false,
  experimental: { optimizePackageImports: ['@phosphor-icons/react'] },
  async rewrites() {
    return [
      { source: '/api/v1/:path*', destination: backend + '/api/v1/:path*' },
      { source: '/mcp', destination: backend + '/mcp' },
      { source: '/storage/:path*', destination: backend + '/storage/:path*' },
    ]
  },
}
export default config
