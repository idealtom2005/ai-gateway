import { Button, Card, Form, InputNumber, Modal, Popconfirm, Radio, Select, Space, Table, Tag } from 'antd'
import { useState } from 'react'
import { api, num, PERIOD, short, useLoad, type Provider, type User } from '../api'

type Input = { user_id: number; provider_id: number; period: string; token_limit: number }
type Quota = Input & { id: number; user_name: string | null; app_name: string | null }

export function QuotaForm({ initial, onClose, onSaved }: { initial?: Input; onClose: () => void; onSaved: () => void }) {
  const [form] = Form.useForm<Input>()
  const [busy, setBusy] = useState(false)
  const { data: users } = useLoad<User[]>('/users')
  const { data: providers } = useLoad<Provider[]>('/providers')
  const save = async (v: Input) => {
    setBusy(true)
    try {
      await api('PUT', '/quotas', v)
      onSaved()
      onClose()
    } catch { /* 已提示 */ } finally {
      setBusy(false)
    }
  }
  return (
    <Modal open title={initial ? '修改配额' : '新建配额'} onCancel={onClose} onOk={form.submit} confirmLoading={busy} okText="保存">
      <Form form={form} layout="vertical" onFinish={save} initialValues={initial ?? { period: 'month', token_limit: 1000000 }}>
        <Form.Item name="user_id" label="用户" rules={[{ required: true, message: '选一个用户' }]}>
          <Select disabled={!!initial} placeholder="选用户"
            options={[{ value: 0, label: '默认（没单独设置的人）' }, ...(users ?? []).map((u) => ({ value: u.id, label: `${u.name}（${u.app_name}）` }))]} />
        </Form.Item>
        <Form.Item name="provider_id" label="API" rules={[{ required: true, message: '选一家 API' }]}>
          <Select disabled={!!initial} placeholder="选 API" options={providers?.map((p) => ({ value: p.id, label: p.name }))} />
        </Form.Item>
        <Form.Item name="period" label="周期"><Radio.Group options={[{ value: 'day', label: '每天' }, { value: 'month', label: '每月' }]} /></Form.Item>
        <Form.Item name="token_limit" label="上限（token）" rules={[{ required: true, message: '填上限' }]} extra="输入和输出加在一起算。填 0 就是不能用">
          <InputNumber min={0} precision={0} step={100000} style={{ width: '100%' }} />
        </Form.Item>
      </Form>
    </Modal>
  )
}

export default function Quotas() {
  const { data, loading, reload } = useLoad<Quota[]>('/quotas')
  const { data: providers } = useLoad<Provider[]>('/providers')
  const [form, setForm] = useState<{ initial?: Input }>()
  return (
    <Card title="配额" extra={<Button type="primary" onClick={() => setForm({})}>新建配额</Button>}>
      <p>先看有没有给这个用户单独设置，没有就用默认配额。改完立刻生效。</p>
      <Table rowKey="id" loading={loading} dataSource={data} pagination={{ pageSize: 20, hideOnSinglePage: true }}
        columns={[
          { title: '用户', render: (_, q) => (q.user_id === 0 ? <Tag color="blue">默认</Tag> : `${q.user_name}（${q.app_name}）`) },
          { title: 'API', render: (_, q) => providers?.find((p) => p.id === q.provider_id)?.name },
          { title: '周期', render: (_, q) => PERIOD[q.period] },
          { title: '上限（token）', align: 'right', render: (_, q) => <span title={num(q.token_limit)}>{short(q.token_limit)}</span> },
          {
            title: '操作', render: (_, { id, user_id, provider_id, period, token_limit }) => (
              <Space>
                <a onClick={() => setForm({ initial: { user_id, provider_id, period, token_limit } })}>修改</a>
                {user_id !== 0 && <Popconfirm title="删掉后这个人改用默认配额" onConfirm={() => api('DELETE', '/quotas/' + id).then(reload).catch(() => {})}><a>删除</a></Popconfirm>}
              </Space>
            ),
          },
        ]} />
      {form && <QuotaForm initial={form.initial} onClose={() => setForm(undefined)} onSaved={reload} />}
    </Card>
  )
}
