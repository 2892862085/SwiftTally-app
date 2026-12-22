import type { Metadata, Viewport } from 'next'
import './globals.css'
import './responsive.css'
import './controls.css'
import './settings.css'
import './planning.css'

export const metadata: Metadata = {
  title: '爪爪记账 · SwiftTally',
  description: '记日常收支，和伴侣分账，为目标攒钱。',
}
export const viewport: Viewport = {
  width: 'device-width',
  initialScale: 1,
  viewportFit: 'cover',
  themeColor: '#fcfaf3',
}
export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="zh-CN">
      <body>{children}</body>
    </html>
  )
}
