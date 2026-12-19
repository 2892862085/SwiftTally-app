'use client'
import { useState, useEffect } from 'react'
import { ArrowClockwise } from '@phosphor-icons/react'
import { request } from '@/lib/api'
import { Segment } from './UI'

export const captchaLabels = { normal: '普通', arithmetic: '算术', chinese: '中文' }
export type CaptchaType = keyof typeof captchaLabels
const hints: Record<CaptchaType, string> = {
  normal: '输入 4 位字母或数字，不区分大小写',
  arithmetic: '只需输入数字，× 表示乘法',
  chinese: '从左至右输入 3 个汉字',
}
type Picture = { type: CaptchaType; image: string; id?: string }

export function useCaptcha(path?: string) {
  const [value, setValue] = useState<Picture>()
  const [issue, setIssue] = useState('')
  const [revision, setRevision] = useState(0)
  useEffect(() => {
    setValue(undefined)
    setIssue('')
    if (!path) return
    let active = true
    request<Picture>('GET', path)
      .then((v) => {
        if (active) setValue(v)
      })
      .catch((e) => {
        if (active) setIssue(e instanceof Error ? e.message : '获取失败，请换一张')
      })
    return () => {
      active = false
    }
  }, [path, revision])
  function reload() {
    setValue(undefined)
    setRevision((n) => n + 1)
  }
  return { value, issue, reload }
}

export function CaptchaImage({
  state,
  preview = false,
  disabled = false,
}: {
  state: ReturnType<typeof useCaptcha>
  preview?: boolean
  disabled?: boolean
}) {
  const { value, issue, reload } = state
  return (
    <div className="captchaSample">
      <button
        type="button"
        className="captchaBitmap"
        aria-label={preview ? '更换预览图片' : '更换图形验证码'}
        disabled={disabled || (!issue && !value)}
        onClick={reload}
      >
        {value ? (
          <img
            width={320}
            height={108}
            alt={preview ? '图形验证码预览' : '图形验证码图片'}
            src={value.image}
          />
        ) : (
          <small>{issue ? '重新获取' : '图片生成中…'}</small>
        )}
      </button>
      <button type="button" className="link" disabled={disabled || (!issue && !value)} onClick={reload}>
        <ArrowClockwise size={17} />
        换一张
      </button>
      {issue && (
        <small role="alert" className="error">
          {issue}
        </small>
      )}
    </div>
  )
}

export function CaptchaSettings({
  mode,
  change,
}: {
  mode: CaptchaType
  change: (type: CaptchaType) => void
}) {
  const sample = useCaptcha('/admin/puzzle?type=' + mode)
  const types = Object.keys(captchaLabels) as CaptchaType[]
  return (
    <fieldset className="captchaSettings">
      <legend>图形验证码类型</legend>
      <Segment
        values={Object.values(captchaLabels)}
        current={captchaLabels[mode]}
        choose={(name) => change(types.find((k) => captchaLabels[k] === name)!)}
      />
      <div className="pictureCheck">
        <CaptchaImage state={sample} preview />
        <small>预览 · {hints[mode]}</small>
      </div>
    </fieldset>
  )
}

export function CaptchaInput({
  state,
  answer,
  onChange,
  disabled,
  send,
}: {
  state: ReturnType<typeof useCaptcha>
  answer: string
  onChange: (s: string) => void
  disabled: boolean
  send: () => void
}) {
  const mode = state.value?.type
  return (
    <div className="pictureCheck">
      <label htmlFor="puzzle-answer">图形验证码</label>
      <CaptchaImage state={state} disabled={disabled} />
      <input
        id="puzzle-answer"
        value={answer}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
            e.preventDefault()
            send()
          }
        }}
        autoComplete="off"
        spellCheck={false}
        autoCapitalize="off"
        inputMode={mode === 'arithmetic' ? 'numeric' : 'text'}
        disabled={disabled || !mode}
        maxLength={12}
        placeholder={
          mode === 'chinese' ? '输入图中汉字' : mode === 'arithmetic' ? '输入计算结果' : '输入图中字符'
        }
      />
      {mode && <small>{hints[mode]}</small>}
    </div>
  )
}
