import { Card, Col, Row, Segmented, Space, Spin, Statistic, Table } from 'antd'
import { useState } from 'react'
import { Bar, BarChart, CartesianGrid, Legend, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { COLORS, num, short, useLoad, yuan, type Provider, type Sums } from '../api'

type Data = { today: Sums; month: Sums; by_provider: (Sums & { provider_id: number })[] | null; daily: (Sums & { day: string; provider_id: number })[] | null }

// 最近 N 天的日期，本地时区。没有调用的日子也要画出来（是 0，不是缺数据）
const lastDays = (n: number) => Array.from({ length: n }, (_, i) => {
  const d = new Date()
  d.setDate(d.getDate() - (n - 1 - i))
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
})

export default function Overview() {
  const [days, setDays] = useState(14)
  const [view, setView] = useState('图')
  const { data } = useLoad<Data>('/overview?days=' + days)
  const { data: providers } = useLoad<Provider[]>('/providers')
  if (!data || !providers) return <Spin />

  const rows = lastDays(days).map((day) => {
    const row: Record<string, string | number> = { day }
    for (const p of providers) row[p.name] = data.daily?.find((d) => d.day === day && d.provider_id === p.id)?.tokens ?? 0
    return row
  })
  const cards = [
    ['今天 token', num(data.today.tokens)], ['今天金额（估算）', yuan(data.today.cost)], ['今天调用次数', num(data.today.requests)],
    ['本月 token', num(data.month.tokens)], ['本月金额（估算）', yuan(data.month.cost)], ['本月调用次数', num(data.month.requests)],
  ]
  return (
    <Space orientation="vertical" size={16} style={{ width: '100%' }}>
      <Row gutter={[16, 16]}>
        {cards.map(([t, v]) => <Col key={t} xs={12} lg={8}><Card size="small"><Statistic title={t} value={v} /></Card></Col>)}
      </Row>
      <Card
        title="每天用了多少 token"
        extra={<Space>
          <Segmented options={['图', '表']} value={view} onChange={(v) => setView(v)} />
          <Segmented options={[{ label: '7 天', value: 7 }, { label: '14 天', value: 14 }, { label: '30 天', value: 30 }]} value={days} onChange={(v) => setDays(v)} />
        </Space>}
      >
        {view === '图' ? (
          <ResponsiveContainer width="100%" height={300}>
            <BarChart data={rows} maxBarSize={28} margin={{ left: 8 }}>
              <CartesianGrid vertical={false} stroke="#eee" />
              <XAxis dataKey="day" tickFormatter={(d: string) => d.slice(5)} tickLine={false} axisLine={{ stroke: '#ccc' }} fontSize={12} />
              <YAxis tickFormatter={short} tickLine={false} axisLine={false} width={64} fontSize={12} allowDecimals={false} />
              <Tooltip formatter={(v) => num(Number(v))} cursor={{ fill: 'rgba(0,0,0,.04)' }} itemStyle={{ color: '#333' }} />
              <Legend formatter={(v) => <span style={{ color: '#333' }}>{v}</span>} />
              {providers.map((p) => <Bar key={p.id} dataKey={p.name} stackId="a" fill={COLORS[p.id]} stroke="#fff" strokeWidth={1} isAnimationActive={false} />)}
            </BarChart>
          </ResponsiveContainer>
        ) : (
          <Table size="small" rowKey="day" pagination={false} dataSource={[...rows].reverse()}
            columns={[{ title: '日期', dataIndex: 'day' }, ...providers.map((p) => ({ title: p.name, dataIndex: p.name, align: 'right' as const, render: num }))]} />
        )}
      </Card>
      <Card title="本月三家各用了多少">
        <Table size="small" rowKey="id" pagination={false} dataSource={providers}
          columns={[
            { title: 'API', render: (_, p) => <Space><span style={{ display: 'inline-block', width: 10, height: 10, borderRadius: 2, background: COLORS[p.id] }} />{p.name}</Space> },
            ...([['调用次数', 'requests'], ['token', 'tokens'], ['金额（估算）', 'cost']] as const).map(([title, k]) => ({
              title, align: 'right' as const,
              render: (_: unknown, p: Provider) => {
                const v = data.by_provider?.find((x) => x.provider_id === p.id)?.[k] ?? 0
                return k === 'cost' ? yuan(v) : num(Number(v))
              },
            })),
          ]} />
      </Card>
    </Space>
  )
}
