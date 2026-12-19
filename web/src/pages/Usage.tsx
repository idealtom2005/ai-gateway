import { Button, Card, Progress, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { num, PERIOD, short, useLoad, yuan, type Provider } from '../api'
import { QuotaForm } from './Quotas'

type Cell = {
  user_id: number; user_name: string; app_name: string; provider_id: number; period: string | null; token_limit: number | null
  is_default: boolean; used: number; reserved: number; month_cost: string; month_requests: number
}

export default function Usage() {
  const nav = useNavigate()
  const { data, loading, reload } = useLoad<Cell[]>('/usage')
  const { data: providers } = useLoad<Provider[]>('/providers')
  const [edit, setEdit] = useState<Cell>()
  const users = [...new Map((data ?? []).map((c) => [c.user_id, c])).values()]

  return (
    <Card title="每个用户用了多少" extra={<Button onClick={reload}>刷新</Button>}>
      <Table rowKey="user_id" loading={loading} dataSource={users} pagination={{ pageSize: 20, hideOnSinglePage: true }} scroll={{ x: 900 }}
        locale={{ emptyText: '还没有用户。应用第一次替某个用户调用时，会自动出现在这里' }}
        columns={[
          { title: '用户', render: (_, u) => <><b>{u.user_name}</b><br /><Typography.Text type="secondary">{u.app_name}</Typography.Text></> },
          ...(providers ?? []).map((p) => ({
            title: p.name, width: 230,
            render: (_: unknown, u: Cell) => {
              const c = data!.find((x) => x.user_id === u.user_id && x.provider_id === p.id)!
              if (c.token_limit === null) return <Tag>没有配额</Tag>
              const taken = c.used + c.reserved
              const pct = c.token_limit ? (taken / c.token_limit) * 100 : 100
              return (
                <>
                  <Progress percent={Math.min(100, Math.round(pct * 10) / 10)} size="small" status={pct >= 95 ? 'exception' : 'normal'} />
                  <div style={{ fontSize: 12 }}>
                    {num(c.used)} / {short(c.token_limit)}（{PERIOD[c.period!]}{c.is_default && '，默认'}）<a onClick={() => setEdit(c)}>改</a>
                  </div>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    剩 {num(Math.max(0, c.token_limit - taken))}{c.reserved > 0 && `，进行中占 ${num(c.reserved)}`}
                  </Typography.Text>
                </>
              )
            },
          })),
          {
            title: '本月', width: 120,
            render: (_, u) => {
              const mine = data!.filter((x) => x.user_id === u.user_id)
              return <>{yuan(mine.reduce((s, x) => s + Number(x.month_cost), 0))}<br /><Typography.Text type="secondary">{num(mine.reduce((s, x) => s + x.month_requests, 0))} 次</Typography.Text></>
            },
          },
          { title: '', width: 80, render: (_, u) => <a onClick={() => nav('/requests?user=' + u.user_id)}>明细</a> },
        ]} />
      {edit && <QuotaForm onClose={() => setEdit(undefined)} onSaved={reload}
        initial={{ user_id: edit.user_id, provider_id: edit.provider_id, period: edit.period ?? 'month', token_limit: edit.token_limit ?? 0 }} />}
    </Card>
  )
}
