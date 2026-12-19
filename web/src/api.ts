// 调后端只走 api() 这一个函数：带上登录 token，出错弹提示。
import { message } from 'antd'
import { useCallback, useEffect, useState } from 'react'

const KEY = 'gw_token'
export const getToken = () => localStorage.getItem(KEY)
export const setToken = (t: string | null) => (t ? localStorage.setItem(KEY, t) : localStorage.removeItem(KEY))

export async function api<T = any>(method: string, path: string, body?: unknown): Promise<T> {
  const token = getToken()
  const res = await fetch('/api' + path, {
    method,
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: 'Bearer ' + token } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
  }).catch(() => null)
  const json = res ? await res.json().catch(() => null) : null
  if (!res || !res.ok || json === null) {
    if (res?.status === 401 && path !== '/login') {
      setToken(null)
      location.href = '/'
    }
    const msg = json?.error ?? '连不上网关，稍后再试'
    message.error(msg)
    throw new Error(msg)
  }
  return json as T
}

// useLoad 进页面时取一次数据，改完之后调 reload 再取。
export function useLoad<T>(path: string) {
  const [data, setData] = useState<T>()
  const [loading, setLoading] = useState(true)
  const reload = useCallback(() => {
    setLoading(true)
    return api<T>('GET', path).then(setData).catch(() => {}).finally(() => setLoading(false))
  }, [path])
  useEffect(() => void reload(), [reload])
  return { data, loading, reload }
}

export type Provider = { id: number; name: string; kind: string; base_url: string; enabled: boolean; has_key: boolean; key_tail: string; updated_at: string }
export type Model = {
  id: number; name: string; provider_id: number; upstream_name: string; max_output: number
  price_hit: string; price_miss: string; price_out: string; peak_multiplier: string; enabled: boolean
}
export type User = { id: number; name: string; app_name: string }
export type Sums = { requests: number; tokens: number; cost: string }

// 每家固定一个颜色，按 id 定，不随数据变
export const COLORS: Record<number, string> = { 1: '#257de0', 2: '#f47230', 3: '#00b894' }

export const num = (n: number) => n.toLocaleString('zh-CN')
export const short = (n: number) => (n >= 1e8 ? +(n / 1e8).toFixed(2) + ' 亿' : n >= 1e4 ? +(n / 1e4).toFixed(1) + ' 万' : num(n))
export const yuan = (s: string | number) => {
  const n = Number(s)
  return '¥' + (n > 0 && n < 0.01 ? n.toFixed(4) : n.toFixed(2))
}
export const PERIOD: Record<string, string> = { day: '每天', month: '每月' }
