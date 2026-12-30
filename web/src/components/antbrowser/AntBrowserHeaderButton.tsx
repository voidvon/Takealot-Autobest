import { useCallback, useEffect, useState } from 'react'
import { Globe, ShieldCheck, Square } from 'lucide-react'
import { api as management } from '../../api/client'
import { useWorkspaceApi } from '../../api/workspace'
import type { AntBrowserStoreStatus } from '../../types'
import { Button } from '../ui/button'
import { toast } from '../ui/use-toast'

interface AntBrowserHeaderButtonProps {
  storeName?: string
  eligible: boolean
  standaloneInstance?: boolean
}

export function AntBrowserHeaderButton({ storeName, eligible, standaloneInstance = false }: AntBrowserHeaderButtonProps) {
  const workspaceApi = useWorkspaceApi()
  const [connected, setConnected] = useState(false)
  const [status, setStatus] = useState<AntBrowserStoreStatus | null>(null)
  const [busy, setBusy] = useState(false)

  const refresh = useCallback(async (signal?: AbortSignal) => {
    if (!eligible || workspaceApi.overview) return
    try {
      const snap = await management.getAntBrowserStatus(signal)
      if (signal?.aborted) return
      setConnected(snap.connected)
      setStatus(snap.stores[workspaceApi.storeId] ?? null)
    } catch {
      // keep previous state
    }
  }, [eligible, workspaceApi.overview, workspaceApi.storeId])

  useEffect(() => {
    if (!eligible || workspaceApi.overview) return
    const controller = new AbortController()
    refresh(controller.signal)
    const timer = setInterval(() => {
      if (!document.hidden) refresh(controller.signal)
    }, 10000)
    return () => {
      controller.abort()
      clearInterval(timer)
    }
  }, [eligible, workspaceApi.overview, refresh])

  if (!eligible || workspaceApi.overview) return null

  const running = status?.running ?? false
  const needsVerification = status?.needs_verification ?? false

  const handleVerify = async () => {
    setBusy(true)
    try {
      const res = await workspaceApi.verifyAntBrowser()
      if (workspaceApi.signal.aborted) return
      toast.success('指纹浏览器会话已恢复', res.message)
      await refresh()
    } catch (err) {
      if (!workspaceApi.signal.aborted) {
        toast.error('指纹浏览器会话检查未通过', err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusy(false)
    }
  }

  const handleLaunch = async (target: 'default' | 'seller' = 'default') => {
    setBusy(true)
    try {
      const { result } = await workspaceApi.launchAntBrowser(target)
      if (workspaceApi.signal.aborted) return
      toast.success(
        target === 'seller'
          ? '已在新标签页打开 Takealot 卖家后台'
          : result.created ? '已创建并启动指纹浏览器实例' : '已打开指纹浏览器实例',
        `${storeName || workspaceApi.storeId} · ${result.launch_code || result.profile_name}`
      )
      await refresh()
    } catch (err) {
      if (!workspaceApi.signal.aborted) {
        toast.error('无法打开指纹浏览器页面', err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusy(false)
    }
  }

  const handleStop = async () => {
    setBusy(true)
    try {
      await workspaceApi.stopAntBrowser()
      if (workspaceApi.signal.aborted) return
      toast.info('已停止指纹浏览器实例', storeName)
      await refresh()
    } catch (err) {
      if (!workspaceApi.signal.aborted) {
        toast.error('停止实例失败', err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex items-center gap-1 shrink-0">
      <Button
        variant="outline"
        size="sm"
        loading={busy}
        onClick={() => handleLaunch(standaloneInstance ? 'seller' : 'default')}
        className={`h-8 text-xs gap-1.5 shrink-0 ${needsVerification ? 'border-amber-500 text-amber-700 bg-amber-50 hover:bg-amber-100 dark:text-amber-300 dark:bg-amber-950' : running && !standaloneInstance ? 'border-emerald-500/50 text-emerald-700 bg-emerald-500/10 hover:bg-emerald-500/20 dark:text-emerald-300' : ''}`}
        title={needsVerification
          ? (status?.verification_message || '请在指纹浏览器窗口完成验证后点击恢复')
          : standaloneInstance
            ? `在当前独立指纹浏览器实例中打开 ${storeName || ''} 卖家后台`
            : running
              ? `在专属指纹浏览器实例中打开 ${storeName || ''}`
              : connected
                ? `启动 ${storeName || ''} 的独立指纹浏览器实例`
                : '尚未安装内置指纹浏览器内核，请先在管理中心或全局设置下载内核'}
      >
        <Globe className="h-3.5 w-3.5" />
        <span className="hidden sm:inline">
          {needsVerification ? '待验证' : standaloneInstance ? '卖家后台' : running ? '实例运行中' : '指纹浏览器'}
        </span>
      </Button>
      {needsVerification && (
        <Button
          variant="outline"
          size="sm"
          disabled={busy}
          onClick={handleVerify}
          className="h-8 text-xs gap-1 border-amber-500 text-amber-700 dark:text-amber-300"
          title="完成指纹浏览器网页验证后检查并恢复跟价"
        >
          <ShieldCheck className="h-3.5 w-3.5" />恢复
        </Button>
      )}
      {running && !standaloneInstance && (
        <Button
          variant="ghost"
          size="icon"
          disabled={busy}
          onClick={handleStop}
          className="h-8 w-8 text-muted-foreground hover:text-destructive"
          title="停止当前店铺的指纹浏览器实例"
          aria-label="停止当前店铺的指纹浏览器实例"
        >
          <Square className="h-3 w-3 fill-current" />
        </Button>
      )}
    </div>
  )
}
