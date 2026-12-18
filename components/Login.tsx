'use client'
import { useState, type FormEvent } from 'react'
import { Eye, EyeSlash } from '@phosphor-icons/react'
import * as api from '@/lib/api'
import { Cat } from './Art'

export function Login({ onSuccess, notice }: { onSuccess: (session: api.Session) => void; notice: string }) {
  const [register, setRegister] = useState(false)
  const [email, setEmail] = useState('')
  const [visible, setVisible] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(notice)

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (busy) return
    const data = new FormData(e.currentTarget)
    const password = String(data.get('password'))
    if (register) {
      const length = Array.from(password).length
      if (!password.trim() || length < 8 || length > 128) {
        setError('密码需为 8 至 128 个字符，不能全为空格')
        return
      }
      if (password !== data.get('confirmation')) {
        setError('两次输入的密码不一致')
        return
      }
    }
    setError('')
    setBusy(true)
    try {
      const authenticate = register ? api.auth.register : api.auth.login
      onSuccess(await authenticate(email.trim(), password))
    } catch (err) {
      setError(api.isApiError(err) ? err.message : '暂时无法连接服务器，请稍后重试')
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="start">
      <section className="card stack w-full">
        <header className="text-center">
          <Cat wink={!register} className="mx-auto mb-2 w-20" />
          <h1>爪爪记账</h1>
          <p className="mt-1 text-muted text-sm">
            {register ? '注册后将为你创建个人账本和日常钱包' : '登录你的账号，继续记账'}
          </p>
        </header>
        <form className="stack" method="post" onSubmit={submit} aria-busy={busy}>
          <label className="field">
            <span>邮箱</span>
            <input
              name="email"
              type="email"
              required
              maxLength={254}
              autoComplete="username"
              autoCapitalize="none"
              placeholder="you@example.com"
              value={email}
              disabled={busy}
              onChange={(e) => setEmail(e.target.value)}
            />
          </label>
          <div className="field">
            <label htmlFor="password">密码</label>
            <div className="relative">
              <input
                key={String(register)}
                id="password"
                name="password"
                type={visible ? 'text' : 'password'}
                required
                disabled={busy}
                autoComplete={register ? 'new-password' : 'current-password'}
                placeholder={register ? '8 至 128 个字符' : '请输入密码'}
              />
              <button
                type="button"
                className="icon absolute right-1 top-0 text-muted"
                aria-label={visible ? '隐藏密码' : '显示密码'}
                onClick={() => setVisible(!visible)}
              >
                {visible ? <EyeSlash size={21} /> : <Eye size={21} />}
              </button>
            </div>
          </div>
          {register && (
            <label className="field">
              <span>确认密码</span>
              <input
                name="confirmation"
                type={visible ? 'text' : 'password'}
                required
                disabled={busy}
                autoComplete="new-password"
                placeholder="请再输入一次密码"
              />
            </label>
          )}
          {error && (
            <p role="alert" className="error">
              {error}
            </p>
          )}
          <button type="submit" className="primary" disabled={busy}>
            {register ? (busy ? '正在注册…' : '注册') : busy ? '正在登录…' : '登录'}
          </button>
        </form>
        <div className="flex items-center justify-center text-muted text-sm gap-1">
          {register ? '已有账号？' : '还没有账号？'}
          <button
            type="button"
            className="link"
            disabled={busy}
            onClick={() => {
              setRegister(!register)
              setError('')
              setVisible(false)
            }}
          >
            {register ? '去登录' : '注册账号'}
          </button>
        </div>
      </section>
    </main>
  )
}
