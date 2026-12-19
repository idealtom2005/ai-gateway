import { Button, Card, Form, Input, Layout, Menu, Typography } from 'antd'
import { useState } from 'react'
import { Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { api, getToken, setToken } from './api'
import Overview from './pages/Overview'
import Usage from './pages/Usage'
import Requests from './pages/Requests'
import Quotas from './pages/Quotas'
import Models from './pages/Models'
import Providers from './pages/Providers'
import Apps from './pages/Apps'

const MENU = [
  { key: '/', label: '总览', el: <Overview /> },
  { key: '/usage', label: '用户用量', el: <Usage /> },
  { key: '/requests', label: '请求明细', el: <Requests /> },
  { key: '/quotas', label: '配额', el: <Quotas /> },
  { key: '/models', label: '模型', el: <Models /> },
  { key: '/providers', label: 'API 密钥', el: <Providers /> },
  { key: '/apps', label: '应用', el: <Apps /> },
]

function Login({ onOk }: { onOk: () => void }) {
  const [busy, setBusy] = useState(false)
  const submit = async (v: { username: string; password: string }) => {
    setBusy(true)
    try {
      setToken((await api<{ token: string }>('POST', '/login', v)).token)
      onOk()
    } catch { /* api() 已经弹过提示 */ } finally {
      setBusy(false)
    }
  }
  return (
    <div style={{ minHeight: '100vh', display: 'grid', placeItems: 'center', background: '#f5f6f8' }}>
      <Card title="AI 网关" style={{ width: 360 }}>
        <Form layout="vertical" onFinish={submit} initialValues={{ username: 'admin' }}>
          <Form.Item name="username" label="账号" rules={[{ required: true }]}><Input autoComplete="username" /></Form.Item>
          <Form.Item name="password" label="密码" rules={[{ required: true }]} extra="在项目 .env 文件的 ADMIN_PASSWORD 里">
            <Input.Password autoComplete="current-password" />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={busy}>登录</Button>
        </Form>
      </Card>
    </div>
  )
}

export default function App() {
  const [authed, setAuthed] = useState(!!getToken())
  const nav = useNavigate()
  const loc = useLocation()
  if (!authed) return <Login onOk={() => setAuthed(true)} />
  return (
    <Layout style={{ minHeight: '100vh' }}>
      <Layout.Sider theme="light" width={180} style={{ borderRight: '1px solid #eee' }}>
        <Typography.Title level={4} style={{ margin: '18px 24px' }}>AI 网关</Typography.Title>
        <Menu selectedKeys={[loc.pathname]} onClick={(e) => nav(e.key)} items={MENU.map(({ key, label }) => ({ key, label }))} style={{ border: 0 }} />
        <Button type="text" style={{ margin: 12 }} onClick={() => { setToken(null); setAuthed(false) }}>退出登录</Button>
      </Layout.Sider>
      <Layout.Content style={{ padding: 24, minWidth: 0 }}>
        <Routes>
          {MENU.map((m) => <Route key={m.key} path={m.key} element={m.el} />)}
          <Route path="*" element={<Navigate to="/" />} />
        </Routes>
      </Layout.Content>
    </Layout>
  )
}
