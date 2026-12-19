import { Alert, Button, Card, Form, Input, Modal, Switch, Table, Typography } from 'antd'
import { useState } from 'react'
import { api, useLoad } from '../api'

type AppRow = { id: number; name: string; key_tail: string; enabled: boolean; created_at: string }

const EXAMPLE = `POST http://localhost:8090/v1/chat/completions
Authorization: Bearer <应用密钥>
X-Gateway-User: <用户名>

{"model": "deepseek-flash", "stream": true, "messages": [{"role": "user", "content": "你好"}]}`

export default function Apps() {
  const { data, loading, reload } = useLoad<AppRow[]>('/apps')
  const [open, setOpen] = useState(false)
  const [created, setCreated] = useState<{ name: string; key: string }>()
  const [form] = Form.useForm()
  const create = async (v: { name: string }) => {
    try {
      setCreated(await api('POST', '/apps', v))
      setOpen(false)
      form.resetFields()
      reload()
    } catch { /* 已提示 */ }
  }
  return (
    <Card title="应用" extra={<Button type="primary" onClick={() => setOpen(true)}>新建应用</Button>}>
      <p>每个接入网关的系统是一个应用，用自己的应用密钥调用，拿不到真正的 API 密钥。</p>
      <Table rowKey="id" loading={loading} dataSource={data} pagination={false}
        columns={[
          { title: '名字', dataIndex: 'name' },
          { title: '密钥', render: (_, a) => 'gw-…' + a.key_tail },
          { title: '创建时间', render: (_, a) => new Date(a.created_at).toLocaleString('zh-CN', { hour12: false }) },
          { title: '启用', render: (_, a) => <Switch checked={a.enabled} onChange={(enabled) => api('PUT', '/apps/' + a.id, { enabled }).then(reload).catch(() => {})} /> },
        ]} />
      <Card size="small" title="怎么接入" style={{ marginTop: 24 }}><pre style={{ margin: 0, whiteSpace: 'pre-wrap' }}>{EXAMPLE}</pre></Card>
      <Modal open={open} title="新建应用" okText="创建" onCancel={() => setOpen(false)} onOk={form.submit}>
        <Form form={form} layout="vertical" onFinish={create}><Form.Item name="name" label="名字" rules={[{ required: true, message: '填个名字' }]}><Input maxLength={64} /></Form.Item></Form>
      </Modal>
      <Modal open={!!created} title={created?.name + ' 的应用密钥'} closable={false} keyboard={false}
        footer={<Button type="primary" onClick={() => setCreated(undefined)}>已经保存好了</Button>}>
        <Alert type="warning" showIcon title="只显示这一次，关掉后查不到了" style={{ marginBottom: 12 }} />
        <Typography.Text code copyable>{created?.key}</Typography.Text>
      </Modal>
    </Card>
  )
}
