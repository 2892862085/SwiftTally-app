// 联调用的最小 API 客户端：直接打后端（绕过 Next 代理），拿到真实 JSON 形状。
const API = process.env.API_BASE || 'http://127.0.0.1:8080'

/** 注册新测试账号并返回带 cookie/CSRF 的调用器。 */
export async function login(email = `e2e_${Date.now()}@example.com`) {
  let cookie = ''
  let csrf = ''
  async function raw(method, path, body, headers = {}) {
    const h = { Accept: 'application/json', ...headers }
    // 契约要求所有非 GET 携带幂等键，注册登录也不例外。
    if (method !== 'GET' && !h['Idempotency-Key']) {
      h['Idempotency-Key'] = 'probe-' + crypto.randomUUID().replace(/-/g, '')
    }
    if (cookie) h.Cookie = cookie
    if (csrf) h['X-CSRF-Token'] = csrf
    if (body !== undefined) h['Content-Type'] = 'application/json'
    const res = await fetch(API + path, {
      method,
      headers: h,
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    const set = res.headers.getSetCookie?.() || []
    for (const c of set) {
      const kv = c.split(';')[0]
      const name = kv.split('=')[0]
      cookie = [cookie.split('; ').filter((x) => x && !x.startsWith(name + '=')), kv].filter(Boolean).join('; ')
    }
    const text = await res.text()
    let data
    try {
      data = text ? JSON.parse(text) : undefined
    } catch {
      data = text
    }
    return { status: res.status, data, res }
  }

  const v = await raw('POST', '/api/v1/auth/register', { email, password: crypto.randomUUID() })
  if (v.status !== 201) throw new Error('register failed: ' + JSON.stringify(v.data))
  csrf = v.data.csrf_token

  const call = async (method, path, payload, opts = {}) => {
    let target = path
    let body
    if (method === 'GET') {
      // GET 的第三个参数当查询串，避免 fetch 因 GET 带 body 报错。
      if (payload && Object.keys(payload).length) {
        const q = new URLSearchParams()
        for (const [k, v] of Object.entries(payload)) if (v !== undefined && v !== null) q.set(k, String(v))
        target += '?' + q.toString()
      }
    } else if (payload !== undefined) {
      body = payload
    }
    const headers = {}
    if (method !== 'GET') headers['Idempotency-Key'] = opts.key || 'probe-' + crypto.randomUUID().replace(/-/g, '')
    if (opts.version !== undefined) headers['If-Match'] = '"' + opts.version + '"'
    const r = await raw(method, target, body, headers)
    return r
  }
  return { email, call, raw, get cookie() { return cookie }, get csrf() { return csrf } }
}

export const B = (bookId) => '/api/v1/books/' + bookId