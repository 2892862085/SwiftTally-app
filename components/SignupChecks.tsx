'use client'
import Script from 'next/script'
import { useState, useEffect, useRef } from 'react'
import { CaptchaInput, useCaptcha } from './Captcha'
import { request } from '@/lib/api'

type Policy = { email: boolean; picture: boolean; site_key: string }
type Turnstile = {
  render: (element: HTMLElement, options: { sitekey: string; action: string; size: string }) => string
  remove: (id: string) => void
}
function TurnstileCheck({ sitekey }: { sitekey: string }) {
  const [ready, setReady] = useState(false),
    [error, setError] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const widget = (window as Window & { turnstile?: Turnstile }).turnstile
    if (!ready || !widget || !box.current) return
    const id = widget.render(box.current, { sitekey, action: 'register', size: 'flexible' })
    return () => widget.remove(id)
  }, [ready, sitekey])
  return (
    <>
      <Script
        src="https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit"
        onReady={() => setReady(true)}
        onError={() => setError(true)}
      />
      <div ref={box} />
      {error && <p className="error">人机验证服务加载失败，请刷新重试</p>}
    </>
  )
}
export function SignupChecks({ email, attempt }: { email: string; attempt: number }) {
  const [policy, setPolicy] = useState<Policy>()
  const [error, setError] = useState(''),
    [answer, choose] = useState('')
  const [seconds, setSeconds] = useState(0),
    [busy, setBusy] = useState(false),
    [sent, setSent] = useState('')
  const puzzle = useCaptcha(policy?.picture && !seconds ? '/auth/puzzle' : undefined)
  useEffect(() => {
    choose('')
  }, [puzzle.value?.id])
  useEffect(() => {
    let active = true
    request<Policy>('GET', '/auth/signup')
      .then((p) => {
        if (active) setPolicy(p)
      })
      .catch(() => {
        if (active) setError('读取注册设置失败，请刷新页面')
      })
    return () => {
      active = false
    }
  }, [])
  useEffect(() => {
    if (!policy?.email) return
    if (sent !== email) setSeconds(0)
    if (!/^[^@ ]+@[^@ ]+\.[^@ ]+$/.test(email)) return
    let active = true
    const id = setTimeout(
      () =>
        request<{ retry_after: number }>('POST', '/auth/cooldown', { body: { email } })
          .then((v) => {
            if (active) setSeconds(v.retry_after)
          })
          .catch(() => {}),
      300,
    )
    return () => {
      active = false
      clearTimeout(id)
    }
  }, [email, policy, sent])
  useEffect(() => {
    if (seconds <= 0) return
    const id = setTimeout(() => setSeconds((n) => Math.max(0, n - 1)), 1000)
    return () => clearTimeout(id)
  }, [seconds])
  const locked = busy || seconds > 0 || !email || !!(policy?.picture && (!puzzle.value?.id || !answer.trim()))
  async function send() {
    if (locked) return
    setBusy(true)
    setError('')
    try {
      const v = await request<{ retry_after: number }>('POST', '/auth/code', {
        body: { email, puzzle: puzzle.value?.id, answer: answer.trim() },
      })
      setSent(email)
      setSeconds(v.retry_after)
    } catch (e) {
      setError((e as Error).message)
      if (e && typeof e === 'object' && 'retryAfter' in e) setSeconds(Number(e.retryAfter) || 0)
    } finally {
      setBusy(false)
      choose('')
      puzzle.reload()
    }
  }
  return (
    <>
      {policy?.email && (
        <>
          {policy.picture && !seconds && (
            <CaptchaInput state={puzzle} answer={answer} onChange={choose} send={send} disabled={busy} />
          )}
          <div className="flex gap-2 items-end">
            <label className="field grow">
              邮箱验证码
              <input
                name="code"
                required
                autoComplete="one-time-code"
                maxLength={6}
                pattern="[0-9]{6}"
                inputMode="numeric"
                placeholder="6 位数字"
              />
            </label>
            <button type="button" className="soft shrink-0" disabled={locked} onClick={send}>
              {seconds ? seconds + ' 秒后重发' : busy ? '发送中' : '发送验证码'}
            </button>
          </div>
          {sent === email && email && <small role="status">邮件已发送，验证码在 10 分钟内有效。</small>}
        </>
      )}
      {policy?.site_key && <TurnstileCheck key={attempt} sitekey={policy.site_key} />}
      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}
    </>
  )
}
