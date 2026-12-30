import { useEffect, useState } from 'react'
import {
  AlertCircle, CheckCircle2, ChevronDown, ChevronUp, Download, Globe, Loader2, Network, X,
} from 'lucide-react'
import type { AntBrowserKernelStatus, SingBoxKernelStatus } from '../../types'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'

interface KernelDownloadWidgetProps {
  chromeKernel?: AntBrowserKernelStatus
  singBoxKernel?: SingBoxKernelStatus
  onRetryChrome: (useProxy: boolean) => void
  onRetrySingBox: (useProxy: boolean) => void
}

type KernelState = AntBrowserKernelStatus | SingBoxKernelStatus

function isActiveDownload(k?: KernelState) {
  return k?.status === 'checking' || k?.status === 'downloading' || k?.status === 'extracting'
}

function formatBytes(n?: number) {
  if (!n || n <= 0) return ''
  if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`
  if (n >= 1024) return `${Math.round(n / 1024)} KB`
  return `${n} B`
}

export function KernelDownloadWidget({
  chromeKernel,
  singBoxKernel,
  onRetryChrome,
  onRetrySingBox,
}: KernelDownloadWidgetProps) {
  const [minimized, setMinimized] = useState(false)
  const [dismissed, setDismissed] = useState(false)
  const [trackedChrome, setTrackedChrome] = useState(false)
  const [trackedSingBox, setTrackedSingBox] = useState(false)

  const chromeActive = isActiveDownload(chromeKernel)
  const singBoxActive = isActiveDownload(singBoxKernel)
  const chromeError = chromeKernel?.status === 'error' && !chromeKernel.installed
  const singBoxError = singBoxKernel?.status === 'error' && !singBoxKernel.installed

  useEffect(() => {
    if (chromeActive || chromeError) {
      setTrackedChrome(true)
      setDismissed(false)
    }
  }, [chromeActive, chromeError])

  useEffect(() => {
    if (singBoxActive || singBoxError) {
      setTrackedSingBox(true)
      setDismissed(false)
    }
  }, [singBoxActive, singBoxError])

  const anyActive = chromeActive || singBoxActive
  const anyError = chromeError || singBoxError
  const showChrome = Boolean(chromeKernel && (chromeActive || chromeError || (trackedChrome && chromeKernel.installed)))
  const showSingBox = Boolean(singBoxKernel && (singBoxActive || singBoxError || (trackedSingBox && singBoxKernel.installed)))
  const hasVisibleItems = showChrome || showSingBox

  // Auto-hide 5 seconds after all tracked downloads finish cleanly.
  useEffect(() => {
    if (!hasVisibleItems || anyActive || anyError) return
    const timer = setTimeout(() => {
      setDismissed(true)
    }, 5000)
    return () => clearTimeout(timer)
  }, [hasVisibleItems, anyActive, anyError])

  if (!hasVisibleItems || dismissed) {
    return null
  }

  const activeItems = [
    ...(showChrome && chromeKernel ? [{ key: 'chrome' as const, label: '指纹浏览器内核', icon: Globe, kernel: chromeKernel, onRetry: onRetryChrome }] : []),
    ...(showSingBox && singBoxKernel ? [{ key: 'singbox' as const, label: 'sing-box 代理内核', icon: Network, kernel: singBoxKernel, onRetry: onRetrySingBox }] : []),
  ]

  const avgPercent = (() => {
    const downloading = activeItems.filter(it => isActiveDownload(it.kernel))
    if (!downloading.length) return 100
    const sum = downloading.reduce((acc, it) => acc + (it.kernel.percent || 0), 0)
    return Math.round(sum / downloading.length)
  })()

  if (minimized) {
    return (
      <div className="fixed bottom-4 right-4 z-40 animate-in fade-in slide-in-from-bottom-2 duration-200">
        <button
          type="button"
          onClick={() => setMinimized(false)}
          className={cn(
            'flex items-center gap-2.5 rounded-full border bg-card/95 backdrop-blur-md px-3.5 py-2 text-xs shadow-lg transition-colors hover:bg-accent/60',
            anyError ? 'border-destructive/50' : 'border-border'
          )}
        >
          {anyActive ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin text-primary shrink-0" />
          ) : anyError ? (
            <AlertCircle className="h-3.5 w-3.5 text-destructive shrink-0" />
          ) : (
            <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500 shrink-0" />
          )}
          <span className="font-medium text-foreground">
            {anyActive
              ? `正在准备运行内核 ${avgPercent}%`
              : anyError
                ? '内核下载异常'
                : '运行内核已就绪'}
          </span>
          <ChevronUp className="h-3.5 w-3.5 text-muted-foreground" />
        </button>
      </div>
    )
  }

  return (
    <div
      role="status"
      aria-live="polite"
      className="fixed bottom-4 right-4 z-40 w-[348px] max-w-[calc(100vw-2rem)] rounded-xl border border-border/90 bg-card/95 backdrop-blur-md shadow-xl animate-in fade-in slide-in-from-bottom-3 duration-200 overflow-hidden"
    >
      {/* Header */}
      <div className="flex items-center justify-between gap-2 border-b border-border/70 px-3.5 py-2.5 bg-muted/30">
        <div className="flex items-center gap-2 min-w-0">
          {anyActive ? (
            <Download className="h-3.5 w-3.5 text-primary animate-pulse shrink-0" />
          ) : anyError ? (
            <AlertCircle className="h-3.5 w-3.5 text-destructive shrink-0" />
          ) : (
            <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500 shrink-0" />
          )}
          <span className="text-xs font-semibold text-foreground truncate">
            {anyActive
              ? '正在自动下载运行内核'
              : anyError
                ? '内核下载遇到问题'
                : '运行内核已准备就绪'}
          </span>
        </div>
        <div className="flex items-center gap-0.5 shrink-0">
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="h-6 w-6 text-muted-foreground hover:text-foreground"
            onClick={() => setMinimized(true)}
            title="最小化"
            aria-label="最小化下载进度"
          >
            <ChevronDown className="h-3.5 w-3.5" />
          </Button>
          {!anyActive && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              className="h-6 w-6 text-muted-foreground hover:text-foreground"
              onClick={() => setDismissed(true)}
              title="关闭"
              aria-label="关闭下载提示"
            >
              <X className="h-3.5 w-3.5" />
            </Button>
          )}
        </div>
      </div>

      {/* Kernel Rows */}
      <div className="divide-y divide-border/60">
        {activeItems.map(({ key, label, icon: Icon, kernel, onRetry }) => {
          const active = isActiveDownload(kernel)
          const err = kernel.status === 'error' && !kernel.installed
          const done = kernel.installed && !active
          const sizeText =
            kernel.total > 0
              ? `${formatBytes(kernel.downloaded)} / ${formatBytes(kernel.total)}`
              : kernel.downloaded > 0
                ? formatBytes(kernel.downloaded)
                : ''
          return (
            <div key={key} className="px-3.5 py-3 space-y-2">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <Icon className={cn(
                    'h-3.5 w-3.5 shrink-0',
                    done ? 'text-emerald-500' : err ? 'text-destructive' : 'text-primary'
                  )} />
                  <span className="text-xs font-medium text-foreground truncate">{label}</span>
                  {kernel.version && (
                    <span className="text-[10px] font-mono text-muted-foreground shrink-0">
                      {kernel.version.replace(/^v/, '')}
                    </span>
                  )}
                </div>
                <span className={cn(
                  'text-[11px] font-mono shrink-0',
                  done ? 'text-emerald-600 dark:text-emerald-400 font-medium' : err ? 'text-destructive' : 'text-muted-foreground'
                )}>
                  {done
                    ? '已就绪'
                    : err
                      ? '失败'
                      : kernel.status === 'extracting'
                        ? '解压中'
                        : kernel.status === 'checking'
                          ? '获取版本'
                          : `${kernel.percent}%`}
                </span>
              </div>

              {active && (
                <>
                  <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                    <div
                      className="h-full rounded-full bg-primary transition-all duration-300"
                      style={{ width: `${Math.max(5, kernel.percent || 5)}%` }}
                    />
                  </div>
                  <div className="flex items-center justify-between text-[11px] text-muted-foreground gap-2">
                    <span className="truncate">{sizeText || kernel.message || '正在准备…'}</span>
                    {kernel.speed && <span className="font-mono shrink-0">{kernel.speed}</span>}
                  </div>
                </>
              )}

              {err && (
                <div className="space-y-2">
                  <p className="text-[11px] text-destructive leading-relaxed break-words">
                    {kernel.error || '下载失败，请检查网络后重试'}
                  </p>
                  <div className="flex items-center gap-1.5">
                    <Button size="sm" variant="default" className="h-6 px-2 text-[11px]" onClick={() => onRetry(true)}>
                      加速重试
                    </Button>
                    <Button size="sm" variant="outline" className="h-6 px-2 text-[11px]" onClick={() => onRetry(false)}>
                      GitHub 直连
                    </Button>
                  </div>
                </div>
              )}
            </div>
          )
        })}
      </div>
    </div>
  )
}
