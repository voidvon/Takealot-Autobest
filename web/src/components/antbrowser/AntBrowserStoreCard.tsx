import { useCallback, useEffect, useState } from 'react'
import { ExternalLink, Globe, Play, RefreshCw, ShieldCheck, Square } from 'lucide-react'
import { api as management } from '../../api/client'
import { useWorkspaceApi } from '../../api/workspace'
import type { AntBrowserLaunchTarget, AntBrowserStatusSnapshot, Store } from '../../types'
import { Badge } from '../ui/badge'
import { Button } from '../ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '../ui/card'
import { toast } from '../ui/use-toast'
import { describeStoreProxy } from './storeProxy'

interface AntBrowserStoreCardProps {
  store: Store
  onRefreshStores: () => Promise<void>
}

export function AntBrowserStoreCard({ store, onRefreshStores }: AntBrowserStoreCardProps) {
  const workspaceApi = useWorkspaceApi()
  const [snapshot, setSnapshot] = useState<AntBrowserStatusSnapshot | null>(null)
  const [loading, setLoading] = useState(true)
  const [busyAction, setBusyAction] = useState<string | null>(null)

  const refreshStatus = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await management.getAntBrowserStatus(signal)
      if (signal?.aborted) return
      setSnapshot(next)
    } catch {
      // ignore transient poll errors
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setSnapshot(null)
    refreshStatus(controller.signal)
    return () => controller.abort()
  }, [refreshStatus, store.id, store.proxy_node_id, store.proxy_url])

  const storeStatus = snapshot?.stores?.[store.id]
  const proxy = describeStoreProxy(store, storeStatus?.proxy_mode_label)
  const connected = snapshot?.connected ?? false
  const running = storeStatus?.running ?? false
  const profileId = storeStatus?.profile_id || store.ant_profile_id || ''
  const launchCode = storeStatus?.launch_code || store.ant_launch_code || ''

  const handleLaunch = async (target: AntBrowserLaunchTarget) => {
    setBusyAction(target)
    try {
      const { result } = await workspaceApi.launchAntBrowser(target)
      if (workspaceApi.signal.aborted) return
      toast.success(
        result.created ? '已创建并启动独立指纹浏览器实例' : '已启动独立指纹浏览器实例',
        `${result.profile_name}${result.launch_code ? ` (${result.launch_code})` : ''}`
      )
      await Promise.all([refreshStatus(), onRefreshStores()])
    } catch (err) {
      if (!workspaceApi.signal.aborted) {
        toast.error('启动指纹浏览器实例失败', err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusyAction(null)
    }
  }

  const handleStop = async () => {
    setBusyAction('stop')
    try {
      await workspaceApi.stopAntBrowser()
      if (workspaceApi.signal.aborted) return
      toast.info('已停止指纹浏览器实例', store.name)
      await refreshStatus()
    } catch (err) {
      if (!workspaceApi.signal.aborted) {
        toast.error('停止指纹浏览器实例失败', err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusyAction(null)
    }
  }

  const handleVerify = async () => {
    setBusyAction('verify')
    try {
      const res = await workspaceApi.verifyAntBrowser()
      if (workspaceApi.signal.aborted) return
      toast.success('指纹浏览器会话验证通过', res.message)
      await Promise.all([refreshStatus(), onRefreshStores()])
    } catch (err) {
      if (!workspaceApi.signal.aborted) {
        toast.error('指纹浏览器会话检查未通过', err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusyAction(null)
    }
  }

  return (
    <Card className="border-border shadow-xs">
      <CardHeader className="pb-3 border-b border-border/60">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="flex items-center gap-2">
            <Globe className="h-4 w-4 text-primary" />
            <CardTitle className="text-base font-semibold">独立指纹浏览器实例</CardTitle>
          </div>
          <div className="flex items-center gap-2">
            {!loading && (
              !connected ? (
                <Badge dot variant="warning">需下载内置内核</Badge>
              ) : storeStatus?.needs_verification ? (
                <Badge dot variant="warning">等待网页验证</Badge>
              ) : running ? (
                <Badge dot variant="success">运行中{storeStatus?.debug_port ? ` :${storeStatus.debug_port}` : ''}</Badge>
              ) : profileId ? (
                <Badge dot variant="secondary">已就绪（未启动）</Badge>
              ) : (
                <Badge variant="outline">首次启动自动创建</Badge>
              )
            )}
            <Button variant="ghost" size="sm" onClick={() => refreshStatus()} disabled={!!busyAction}>
              <RefreshCw className="h-3.5 w-3.5" />刷新
            </Button>
          </div>
        </div>
        <CardDescription className="text-xs">
          每家 Takealot 店铺独占一个指纹浏览器环境（固定硬件指纹、独立 Cookie 与用户目录），禁止跨店铺共用实例。
        </CardDescription>
      </CardHeader>

      <CardContent className="p-4 sm:p-6 space-y-4">
        {!loading && !connected && (
          <div role="alert" className="rounded-lg border border-amber-500/40 bg-amber-500/10 px-3.5 py-2.5 text-xs text-amber-800 dark:text-amber-200">
            {snapshot?.error || '尚未安装内置指纹浏览器内核，请在管理中心或「全局设置」点击一键下载内核。'}
          </div>
        )}

        {storeStatus?.needs_verification && (
          <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/50 bg-amber-500/10 px-3.5 py-2.5 text-xs text-amber-900 dark:text-amber-200">
            <span>{storeStatus.verification_message || '当前店铺指纹浏览器实例需要完成 Cloudflare 验证，完成后请点击“检查并恢复”。'}</span>
            <Button size="sm" variant="outline" loading={busyAction === 'verify'} disabled={!!busyAction} onClick={handleVerify} className="h-7 text-xs gap-1">
              <ShieldCheck className="h-3.5 w-3.5" />检查并恢复
            </Button>
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/20 px-3.5 py-3 text-xs">
          <div className="space-y-1 min-w-0">
            <div className="flex items-center gap-2 flex-wrap">
              <span className="font-medium text-foreground">
                {storeStatus?.profile_name || (profileId ? `实例 ${profileId}` : '尚未创建专属实例')}
              </span>
              {launchCode && (
                <Badge variant="outline" className="font-mono text-[11px]">{launchCode}</Badge>
              )}
              <Badge variant="secondary" className="text-[11px]">代理：{proxy.label}</Badge>
            </div>
            <p className="text-[11px] text-muted-foreground">
              {proxy.description}
            </p>
            {storeStatus?.last_error && (
              <p className="text-[11px] text-destructive">最近异常：{storeStatus.last_error}</p>
            )}
          </div>

          <div className="flex items-center gap-2 flex-wrap shrink-0">
            <Button
              size="sm"
              onClick={() => handleLaunch('default')}
              loading={busyAction === 'default'}
              disabled={!!busyAction}
              className="gap-1.5 text-xs"
            >
              <Play className="h-3.5 w-3.5" />
              {running ? '打开实例' : '启动实例'}
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={() => handleLaunch('seller')}
              loading={busyAction === 'seller'}
              disabled={!!busyAction}
              className="gap-1.5 text-xs"
            >
              <ExternalLink className="h-3.5 w-3.5" />
              打开卖家后台
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={handleVerify}
              loading={busyAction === 'verify'}
              disabled={!!busyAction || !connected}
              className="gap-1.5 text-xs"
            >
              <ShieldCheck className="h-3.5 w-3.5" />
              检查并恢复
            </Button>
            {running && (
              <Button
                size="sm"
                variant="destructive"
                onClick={handleStop}
                loading={busyAction === 'stop'}
                disabled={!!busyAction}
                className="gap-1.5 text-xs"
              >
                <Square className="h-3 w-3 fill-current" />
                停止实例
              </Button>
            )}
          </div>
        </div>
      </CardContent>
    </Card>
  )
}
