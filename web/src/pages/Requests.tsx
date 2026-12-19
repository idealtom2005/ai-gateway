import { Button, Card, Select, Space, Table, Tag, Tooltip } from 'antd'
import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { num, useLoad, yuan, type Provider, type User } from '../api'

type Row = {
  id: number; request_id: string; user_name: string; app_name: string; provider_id: number; model_name: string; stream: boolean; status: string
  reserved_tokens: number; prompt_tokens: number; cached_tokens: number; completion_tokens: number; reasoning_tokens: number; total_tokens: number
  estimated: boolean; cost: string; first_token_ms: number; duration_ms: number; error: string; created_at: string
}
const STATUS: Record<string, [string, string]> = {
  pending: ['进行中', 'processing'], ok: ['成功', 'success'], failed: ['失败', 'error'], canceled: ['中途断开', 'warning'], expired: ['超时释放', 'default'],
}
const sec = (ms: number) => (ms ? (ms / 1000).toFixed(2) + 's' : '—')

export default function Requests() {
  const [params, setParams] = useSearchParams()
  const [page, setPage] = useState(1)
  const get = (k: string) => params.get(k) ?? ''
  const set = (k: string, v?: string | number) => {
    const p = new URLSearchParams(params)
    if (v) p.set(k, String(v))
    else p.delete(k)
    setParams(p)
    setPage(1)
  }
  const { data, loading, reload } = useLoad<{ list: Row[]; total: number }>(`/requests?page=${page}&size=20&user_id=${get('user')}&provider_id=${get('provider')}&status=${get('status')}`)
  const { data: users } = useLoad<User[]>('/users')
  const { data: providers } = useLoad<Provider[]>('/providers')

  return (
    <Card title="请求明细" extra={<Button onClick={reload}>刷新</Button>}>
      <Space style={{ marginBottom: 16 }} wrap>
        <Select allowClear placeholder="全部用户" style={{ width: 200 }} value={users && get('user') ? Number(get('user')) : undefined} onChange={(v) => set('user', v)}
          options={users?.map((u) => ({ value: u.id, label: `${u.name}（${u.app_name}）` }))} />
        <Select allowClear placeholder="全部 API" style={{ width: 130 }} value={providers && get('provider') ? Number(get('provider')) : undefined} onChange={(v) => set('provider', v)}
          options={providers?.map((p) => ({ value: p.id, label: p.name }))} />
        <Select allowClear placeholder="全部状态" style={{ width: 130 }} value={get('status') || undefined} onChange={(v) => set('status', v)}
          options={Object.entries(STATUS).map(([value, [label]]) => ({ value, label }))} />
      </Space>
      <Table size="small" rowKey="id" loading={loading} dataSource={data?.list} scroll={{ x: 1000 }}
        pagination={{ current: page, total: data?.total, pageSize: 20, onChange: setPage, showSizeChanger: false, showTotal: (t) => `共 ${t} 条` }}
        columns={[
          { title: '时间', width: 160, render: (_, r) => new Date(r.created_at).toLocaleString('zh-CN', { hour12: false }) },
          { title: '用户', render: (_, r) => <Tooltip title={r.app_name}>{r.user_name}</Tooltip> },
          { title: '模型', dataIndex: 'model_name' },
          { title: '状态', render: (_, r) => <Tooltip title={r.error}><Tag color={STATUS[r.status]?.[1]}>{STATUS[r.status]?.[0] ?? r.status}</Tag></Tooltip> },
          { title: '输入', align: 'right', render: (_, r) => <Tooltip title={`其中命中缓存 ${num(r.cached_tokens)}`}>{num(r.prompt_tokens)}</Tooltip> },
          { title: '输出', align: 'right', render: (_, r) => <Tooltip title={`其中思考过程 ${num(r.reasoning_tokens)}`}>{num(r.completion_tokens)}</Tooltip> },
          { title: '合计', align: 'right', render: (_, r) => <>{r.estimated && <Tag>估算</Tag>}<b>{num(r.total_tokens)}</b></> },
          { title: '金额', align: 'right', render: (_, r) => yuan(r.cost) },
          { title: '首字', align: 'right', render: (_, r) => sec(r.first_token_ms) },
          { title: '总耗时', align: 'right', render: (_, r) => sec(r.duration_ms) },
        ]} />
    </Card>
  )
}
