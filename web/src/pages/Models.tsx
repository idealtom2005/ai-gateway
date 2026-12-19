import { Button, Card, Col, Form, Input, InputNumber, Modal, Row, Select, Switch, Table, Tag } from 'antd'
import { useState } from 'react'
import { api, num, useLoad, type Model, type Provider } from '../api'

function ModelForm({ initial, providers, onClose, onSaved }: { initial?: Model; providers: Provider[]; onClose: () => void; onSaved: () => void }) {
  const [form] = Form.useForm()
  const [busy, setBusy] = useState(false)
  const save = async (v: any) => {
    setBusy(true)
    try {
      await api(initial ? 'PUT' : 'POST', '/models' + (initial ? '/' + initial.id : ''), { ...v, upstream_name: v.upstream_name || v.name })
      onSaved()
      onClose()
    } catch { /* 已提示 */ } finally {
      setBusy(false)
    }
  }
  const required = [{ required: true, message: '必填' }]
  const price = (name: string, label: string) => (
    <Col span={8}><Form.Item name={name} label={label} rules={required}><InputNumber min={0} max={99999} style={{ width: '100%' }} /></Form.Item></Col>
  )
  const values = initial
    ? { ...initial, price_hit: Number(initial.price_hit), price_miss: Number(initial.price_miss), price_out: Number(initial.price_out), peak_multiplier: Number(initial.peak_multiplier) }
    : { max_output: 8192, price_hit: 0, price_miss: 0, price_out: 0, peak_multiplier: 1, enabled: true }
  return (
    <Modal open title={initial ? '修改模型' : '添加模型'} onCancel={onClose} onOk={form.submit} confirmLoading={busy} okText="保存" width={600}>
      <Form form={form} layout="vertical" onFinish={save} initialValues={values}>
        <Form.Item name="provider_id" label="哪家 API" rules={required}><Select options={providers.map((p) => ({ value: p.id, label: p.name }))} /></Form.Item>
        <Row gutter={12}>
          <Col span={12}><Form.Item name="name" label="模型名" extra="应用请求时写的名字" rules={required}><Input /></Form.Item></Col>
          <Col span={12}><Form.Item name="upstream_name" label="上游模型名" extra="这家 API 文档里的名字，不填就和模型名一样"><Input /></Form.Item></Col>
        </Row>
        <Form.Item name="max_output" label="一次最多生成多少 token" extra="调用前会按它先占住额度。设得太小，思考型模型可能只来得及思考、没有回答" rules={required}>
          <InputNumber min={1} max={1000000} precision={0} style={{ width: '100%' }} />
        </Form.Item>
        <Row gutter={12}>{price('price_hit', '输入价（命中缓存）')}{price('price_miss', '输入价（没命中）')}{price('price_out', '输出价')}</Row>
        <Row gutter={12}>
          <Col span={16}>
            <Form.Item name="peak_multiplier" label="高峰价格倍数" extra="单价是元 / 百万 token。DeepSeek 工作日 9–12 点、14–18 点是 2 倍，单价填空闲时段的；不分时段填 1" rules={required}>
              <InputNumber min={1} max={99} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
          <Col span={8}><Form.Item name="enabled" label="启用" valuePropName="checked"><Switch /></Form.Item></Col>
        </Row>
      </Form>
    </Modal>
  )
}

export default function Models() {
  const { data, loading, reload } = useLoad<Model[]>('/models')
  const { data: providers } = useLoad<Provider[]>('/providers')
  const [form, setForm] = useState<{ initial?: Model }>()
  const price = (title: string, k: 'price_hit' | 'price_miss' | 'price_out') => ({ title, align: 'right' as const, render: (_: unknown, m: Model) => Number(m[k]) })
  return (
    <Card title="模型" extra={<Button type="primary" onClick={() => setForm({})}>添加模型</Button>}>
      <p>单价是元 / 百万 token，只用来估算金额，不影响配额。</p>
      <Table rowKey="id" loading={loading} dataSource={data} pagination={false} scroll={{ x: 900 }}
        columns={[
          { title: '模型名', render: (_, m) => <><b>{m.name}</b>{m.upstream_name !== m.name && <div>上游：{m.upstream_name}</div>}</> },
          { title: 'API', render: (_, m) => providers?.find((p) => p.id === m.provider_id)?.name },
          { title: '输出上限', align: 'right', render: (_, m) => num(m.max_output) },
          price('输入（命中缓存）', 'price_hit'), price('输入（没命中）', 'price_miss'), price('输出', 'price_out'),
          { title: '高峰', render: (_, m) => (Number(m.price_out) === 0 ? <Tag color="warning">单价没填</Tag> : Number(m.peak_multiplier) > 1 ? '×' + Number(m.peak_multiplier) : '—') },
          { title: '状态', render: (_, m) => (m.enabled ? <Tag color="success">启用</Tag> : <Tag>停用</Tag>) },
          { title: '操作', render: (_, m) => <a onClick={() => setForm({ initial: m })}>修改</a> },
        ]} />
      {form && providers && <ModelForm initial={form.initial} providers={providers} onClose={() => setForm(undefined)} onSaved={reload} />}
    </Card>
  )
}
