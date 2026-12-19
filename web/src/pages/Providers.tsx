import { Alert, Button, Card, Col, Form, Input, Modal, Row, Space, Switch, Tag, Typography } from 'antd'
import { useState } from 'react'
import { api, useLoad, type Provider } from '../api'

function ProviderCard({ p, reload }: { p: Provider; reload: () => void }) {
  const [edit, setEdit] = useState<'key' | 'base' | null>(null)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; model: string; ms?: number; message?: string }>()
  const [form] = Form.useForm()

  const run = async (f: () => Promise<unknown>) => {
    setBusy(true)
    try {
      await f()
    } catch { /* 已提示 */ } finally {
      setBusy(false)
    }
  }
  const save = (v: { key?: string; base_url?: string }) => run(async () => {
    if (edit === 'key') await api('PUT', `/providers/${p.id}/key`, { key: v.key })
    else await api('PUT', `/providers/${p.id}`, { base_url: v.base_url, enabled: p.enabled })
    setEdit(null)
    setResult(undefined)
    reload()
  })
  const toggle = (enabled: boolean) => run(async () => {
    await api('PUT', '/providers/' + p.id, { base_url: p.base_url, enabled })
    reload()
  })
  const test = () => run(async () => {
    setResult(undefined)
    setResult(await api('POST', `/providers/${p.id}/test`))
  })
  return (
    <Card title={p.name} extra={<Switch checked={p.enabled} checkedChildren="启用" unCheckedChildren="停用" onChange={toggle} />}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        <div>密钥：{p.has_key ? <Tag color="success">已填，末 4 位 {p.key_tail || '—'}</Tag> : <Tag color="warning">还没填</Tag>}</div>
        <Typography.Text type="secondary">{p.base_url}</Typography.Text>
        <Space wrap>
          <Button type={p.has_key ? 'default' : 'primary'} onClick={() => setEdit('key')}>{p.has_key ? '更换密钥' : '填写密钥'}</Button>
          <Button disabled={!p.has_key} loading={busy} onClick={test}>测试</Button>
          <Button type="text" onClick={() => setEdit('base')}>改地址</Button>
        </Space>
        {result && <Alert showIcon type={result.ok ? 'success' : 'error'} title={result.ok ? `${result.model} 正常，用了 ${(result.ms! / 1000).toFixed(1)} 秒` : `${result.model} 没通过：${result.message}`} />}
      </Space>
      {edit && (
        <Modal open title={edit === 'key' ? p.name + ' 的 API 密钥' : p.name + ' 的接口地址'} okText="保存" confirmLoading={busy} onCancel={() => setEdit(null)} onOk={form.submit}>
          <Form form={form} layout="vertical" onFinish={save} preserve={false} initialValues={{ base_url: p.base_url }}>
            {edit === 'key'
              ? <Form.Item name="key" extra="加密后保存，保存后页面上只能看到末 4 位" rules={[{ required: true, message: '粘贴密钥' }]}><Input.Password autoComplete="new-password" placeholder="粘贴密钥" /></Form.Item>
              : <Form.Item name="base_url" extra="到 /chat/completions 前面为止。密钥会发到这个地址，别填不信任的" rules={[{ required: true, message: '必填' }]}><Input /></Form.Item>}
          </Form>
        </Modal>
      )}
    </Card>
  )
}

export default function Providers() {
  const { data, reload } = useLoad<Provider[]>('/providers')
  return <Row gutter={[16, 16]}>{data?.map((p) => <Col key={p.id} xs={24} xl={8}><ProviderCard p={p} reload={reload} /></Col>)}</Row>
}
