import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { CheckCircle2, Download, Globe, PlugZap, Save, XCircle } from 'lucide-react'
import { api } from '../../api/client'
import type { AntBrowserKernelStatus, AntBrowserTestResult } from '../../types'
import { Button } from '../ui/button'
import { Input } from '../ui/input'
import { Switch } from '../ui/switch'
import { toast } from '../ui/use-toast'

interface AntBrowserSettingsPanelProps {
  onUpdated?: () => void
}

export function AntBrowserSettingsPanel({ onUpdated }: AntBrowserSettingsPanelProps) {
  const [chromePath, setChromePath] = useState('')
  const [openWorkspace, setOpenWorkspace] = useState(true)
  const [openSellerPortal, setOpenSellerPortal] = useState(true)
  const [sellerUrl, setSellerUrl] = useState('https://sellers.takealot.com')
  const [routeApiTraffic, setRouteApiTraffic] = useState(true)
  const [kernel, setKernel] = useState<AntBrowserKernelStatus | null>(null)
  const [useProxyDownload, setUseProxyDownload] = useState(true)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<AntBrowserTestResult | null>(null)
  const [error, setError] = useState('')

  const refreshKernel = useCallback(async (signal?: AbortSignal) => {
    try {
      const st = await api.getAntBrowserKernel(signal)
      if (!signal?.aborted) setKernel(st)
      return st
    } catch {
      return null
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    Promise.all([
      api.getAntBrowserConfig(controller.signal),
      api.getAntBrowserKernel(controller.signal).catch(() => null),
    ]).then(([{ config: loaded }, kernelSt]) => {
      if (controller.signal.aborted) return
      setChromePath(loaded.chrome_path || '')
      setOpenWorkspace(loaded.open_workspace)
      setOpenSellerPortal(loaded.open_seller_portal)
      setSellerUrl(loaded.seller_url)
      setRouteApiTraffic(loaded.route_api_traffic)
      if (kernelSt) setKernel(kernelSt)
    }).catch(err => {
      if (!controller.signal.aborted) {
        setError(err instanceof Error ? err.message : '读取指纹浏览器配置失败')
      }
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false)
    })
    return () => controller.abort()
  }, [])

  const downloading = kernel?.status === 'checking' || kernel?.status === 'downloading' || kernel?.status === 'extracting'

  useEffect(() => {
    if (!downloading) return
    const controller = new AbortController()
    const timer = setInterval(async () => {
      const st = await refreshKernel(controller.signal)
      if (st && (st.status === 'ready' || st.status === 'error')) {
        onUpdated?.()
      }
    }, 800)
    return () => {
      controller.abort()
      clearInterval(timer)
    }
  }, [downloading, refreshKernel, onUpdated])

  const buildPatch = () => ({
    chrome_path: chromePath.trim(),
    open_workspace: openWorkspace,
    open_seller_portal: openSellerPortal,
    seller_url: sellerUrl.trim() || 'https://sellers.takealot.com',
    route_api_traffic: routeApiTraffic,
  })

  const handleDownloadKernel = async () => {
    setError('')
    setTestResult(null)
    try {
      const res = await api.downloadAntBrowserKernel({ proxy: useProxyDownload })
      setKernel(res.kernel)
      toast.info('已开始下载内置指纹浏览器内核', '下载并解压完成后即可直接启动店铺实例')
    } catch (err) {
      setError(err instanceof Error ? err.message : '启动下载失败')
    }
  }

  const handleTest = async () => {
    setTesting(true)
    setError('')
    setTestResult(null)
    try {
      const res = await api.testAntBrowser(buildPatch())
      setTestResult(res)
    } catch (err) {
      setError(err instanceof Error ? err.message : '检测内核失败')
    } finally {
      setTesting(false)
    }
  }

  const handleSave = async (event: FormEvent) => {
    event.preventDefault()
    setSaving(true)
    setError('')
    setTestResult(null)
    try {
      const { config: updated } = await api.updateAntBrowserConfig(buildPatch())
      setChromePath(updated.chrome_path || '')
      setOpenWorkspace(updated.open_workspace)
      setOpenSellerPortal(updated.open_seller_portal)
      setSellerUrl(updated.seller_url)
      setRouteApiTraffic(updated.route_api_traffic)
      await refreshKernel()
      toast.success('指纹浏览器配置已保存', '已应用内置 Fingerprint Chromium 内核配置')
      onUpdated?.()
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存指纹浏览器配置失败')
    } finally {
      setSaving(false)
    }
  }

  if (loading) {
    return <p className="text-xs text-muted-foreground">正在加载指纹浏览器配置…</p>
  }

  return (
    <form onSubmit={handleSave} onChange={() => setTestResult(null)} className="space-y-3 border-t pt-4">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-sm font-semibold">
          <Globe className="size-4 text-primary" />
          <span>内置指纹浏览器内核</span>
        </div>
        <span className="text-[11px] text-muted-foreground">每家店铺独立 1:1 浏览器实例</span>
      </div>

      <div className="space-y-2.5 rounded-lg border bg-muted/20 p-3 text-xs">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="space-y-0.5 min-w-0">
            <div className="font-medium text-foreground">
              {kernel?.installed ? `内置内核已就绪${kernel.version ? ` (${kernel.version})` : ''}` : '尚未下载内置 Fingerprint Chromium 内核'}
            </div>
            <div className="text-[11px] text-muted-foreground truncate" title={kernel?.executable_path || ''}>
              {kernel?.installed
                ? kernel.executable_path
                : '基于开源 adryfish/fingerprint-chromium，下载后保存在软件数据目录 data/chrome/'}
            </div>
          </div>
          <Button type="button" size="sm" variant={kernel?.installed ? 'outline' : 'default'} loading={downloading} onClick={handleDownloadKernel}>
            <Download className="size-3.5" />
            {kernel?.installed ? '更新内核' : '一键下载内核'}
          </Button>
        </div>

        <div className="flex items-center justify-between gap-2 pt-1 border-t border-border/60">
          <span className="text-[11px] text-muted-foreground">使用 GitHub 加速代理（gh-proxy.com，推荐国内网络开启）</span>
          <Switch
            checked={useProxyDownload}
            disabled={downloading}
            onCheckedChange={setUseProxyDownload}
          />
        </div>

        {downloading && kernel && (
          <div className="space-y-1">
            <div className="flex justify-between text-[11px] text-muted-foreground">
              <span>{kernel.message || '正在下载…'}</span>
              <span>{kernel.percent}%{kernel.speed ? ` · ${kernel.speed}` : ''}</span>
            </div>
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
              <div className="h-full bg-primary transition-all duration-300" style={{ width: `${Math.max(4, kernel.percent)}%` }} />
            </div>
          </div>
        )}

        {kernel?.status === 'error' && kernel.error && (
          <p role="alert" className="text-[11px] text-destructive">{kernel.error}</p>
        )}

        <div className="space-y-1 pt-1">
          <label htmlFor="ant-chrome-path" className="text-[11px] text-muted-foreground">自定义内核路径（可选，留空自动检测）</label>
          <Input
            id="ant-chrome-path"
            value={chromePath}
            onChange={e => setChromePath(e.target.value)}
            placeholder="留空自动使用 data/chrome/ 内核"
            className="h-7 font-mono text-[11px]"
          />
        </div>
      </div>

      <div className="space-y-2 rounded-lg border bg-muted/30 p-3 text-xs">
        <div className="flex items-start justify-between gap-3 pb-2 border-b border-border/60">
          <div className="space-y-0.5">
            <div className="font-medium text-foreground">跟价 / 抓价流量走指纹浏览器（同指纹同出口）</div>
            <p className="text-[11px] text-muted-foreground">
              开启后，自动跟价、前台抓价、同步与改价均通过对应店铺的独立指纹实例发起，不走本机直连。
            </p>
          </div>
          <Switch checked={routeApiTraffic} onCheckedChange={setRouteApiTraffic} />
        </div>
        <div className="flex items-center justify-between gap-2">
          <span>启动实例时打开本地店铺工作台</span>
          <Switch aria-label="启动实例时打开本地店铺工作台" checked={openWorkspace} onCheckedChange={setOpenWorkspace} />
        </div>
        <div className="flex items-center justify-between gap-2">
          <span>启动实例时打开 Takealot 卖家后台</span>
          <Switch aria-label="启动实例时打开 Takealot 卖家后台" checked={openSellerPortal} onCheckedChange={setOpenSellerPortal} />
        </div>
        {openSellerPortal && (
          <div className="space-y-1 pt-1">
            <label htmlFor="ant-seller-url" className="text-[11px] text-muted-foreground">卖家后台入口地址</label>
            <Input
              id="ant-seller-url"
              value={sellerUrl}
              onChange={e => setSellerUrl(e.target.value)}
              placeholder="https://sellers.takealot.com"
              className="h-7 font-mono text-[11px]"
            />
          </div>
        )}
      </div>

      {testResult && (
        <div className={`flex items-start gap-2 rounded-md border px-2.5 py-2 text-xs ${testResult.ok ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'border-destructive/40 bg-destructive/5 text-destructive'}`}>
          {testResult.ok ? <CheckCircle2 className="mt-0.5 size-3.5 shrink-0" /> : <XCircle className="mt-0.5 size-3.5 shrink-0" />}
          <span>{testResult.message}</span>
        </div>
      )}
      {error && (
        <p role="alert" className="text-xs text-destructive">{error}</p>
      )}

      <div className="flex items-center justify-end gap-2 pt-1">
        <Button type="button" size="sm" variant="outline" loading={testing} disabled={saving} onClick={handleTest}>
          <PlugZap className="size-3.5" />检测内核
        </Button>
        <Button type="submit" size="sm" loading={saving} disabled={testing}>
          <Save className="size-3.5" />保存配置
        </Button>
      </div>
    </form>
  )
}
