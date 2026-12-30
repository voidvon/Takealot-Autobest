import type { ReactNode } from 'react'
import type { EngineStatus, StoreSummary } from '../../types'
import { WindowControls } from './WindowControls'
import { WindowsControls } from './WindowsControls'
import { Button } from '../ui/button'
import { Badge } from '../ui/badge'
import { ArrowLeft, Play, Pause, Square, Sparkles, Store as StoreIcon, Globe } from 'lucide-react'
import { formatMinutesSeconds } from '../../lib/countdown'

interface HeaderProps {
  version: string
  status: EngineStatus
  onStartReprice: () => void
  onPauseReprice: () => void
  onStopReprice: () => void
  loadingAction: boolean
  stores?: StoreSummary[]
  currentStoreId?: string
  standaloneInstance?: boolean
  updateInfo?: import('../../types').UpdateInfo | null
  onOpenUpdate?: () => void
  sessionControl?: ReactNode
}

export const Header: React.FC<HeaderProps> = ({
  version,
  status,
  onStartReprice,
  onPauseReprice,
  onStopReprice,
  loadingAction,
  stores = [],
  currentStoreId = '',
  standaloneInstance = false,
  updateInfo,
  onOpenUpdate,
  sessionControl,
}) => {
  const overview = currentStoreId === 'all'
  const currentStore = stores.find((s) => s.id === currentStoreId)
  const isRunningActive = status.is_running && !status.is_paused

  const handleDoubleClick = () => {
    const rt = (window as any).runtime
    if (typeof rt?.WindowToggleMaximise === 'function') {
      rt.WindowToggleMaximise()
    }
  }

  return (
    <header
      className="sticky top-0 z-40 w-full shrink-0 border-b border-border bg-background/95 backdrop-blur-sm select-none"
      style={{ '--wails-draggable': 'drag', WebkitAppRegion: 'drag' } as React.CSSProperties}
      onDoubleClick={handleDoubleClick}
    >
      <div className="flex h-14 items-center justify-between px-4 sm:px-6 gap-2">
        {/* Brand & Single-Store Identity */}
        <div
          className="flex items-center gap-2 min-w-0"
          style={{ '--wails-draggable': 'no-drag', WebkitAppRegion: 'no-drag' } as React.CSSProperties}
        >
          {/* In-page Window Controls (Traffic Lights) */}
          <WindowControls />

          {!standaloneInstance && (
            <Button asChild variant="ghost" size="sm" className="h-8 px-2 text-xs" title="返回管理中心" aria-label="返回管理中心">
              <a href="#/"><ArrowLeft className="h-3.5 w-3.5" /><span className="hidden sm:inline">管理中心</span></a>
            </Button>
          )}

          <div className="flex items-center gap-2 min-w-0">
            <div
              className="inline-flex h-8 items-center gap-2 rounded-md border border-border/80 bg-muted/40 px-2.5 text-xs min-w-0 max-w-[260px]"
              title={currentStore ? `${currentStore.name} · ${currentStore.group || '未分组'} · ${currentStore.id}` : '跨店汇总'}
            >
              {overview ? (
                <Globe className="h-3.5 w-3.5 shrink-0 text-primary" />
              ) : (
                <StoreIcon className="h-3.5 w-3.5 shrink-0 text-primary" />
              )}
              <span className="truncate font-medium text-foreground">
                {overview ? `跨店汇总 (${stores.length})` : (currentStore?.name || currentStoreId)}
              </span>
              {!overview && currentStore?.group && (
                <span className="hidden md:inline truncate text-[11px] text-muted-foreground border-l border-border/70 pl-2">
                  {currentStore.group}
                </span>
              )}
              {isRunningActive && (
                <span className="flex h-2 w-2 shrink-0 rounded-full bg-emerald-500 ring-2 ring-emerald-500/20" />
              )}
            </div>

            <Badge
              variant="secondary"
              onClick={onOpenUpdate}
              className="hidden lg:inline-flex text-[10px] font-mono px-1.5 h-5 shrink-0 cursor-pointer hover:bg-muted/80 transition-colors"
              title="点击查看更新"
            >
              v{version}
            </Badge>
            {updateInfo?.has_update && (
              <button
                type="button"
                onClick={onOpenUpdate}
                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 border border-emerald-500/30 hover:bg-emerald-500/25 transition-all cursor-pointer animate-pulse shrink-0"
                title="发现新版本，点击查看并更新"
              >
                <Sparkles className="h-3 w-3" />
                <span>可更新 v{updateInfo.version}</span>
              </button>
            )}
          </div>
        </div>

        {/* Engine Live Metrics & Controls */}
        <div
          className="flex items-center gap-2 sm:gap-3 shrink-0"
          style={{ '--wails-draggable': 'no-drag', WebkitAppRegion: 'no-drag' } as React.CSSProperties}
        >
          {sessionControl}
          {/* Quick Metrics */}
          <div className="hidden xl:flex items-center gap-4 pr-3 border-r border-border text-xs shrink-0">
            <div className="flex items-center gap-1.5">
              <span className="text-muted-foreground text-[11px]">引擎态势:</span>
              {!status.is_running ? (
                <Badge variant="secondary" dot className="text-[10px] h-5">
                  已停止
                </Badge>
              ) : status.is_paused ? (
                <Badge variant="warning" dot className="text-[10px] h-5">
                  {status.membership_verification_required ? '等待会员验证' : status.verification_required ? '等待验证' : '已暂停'}
                </Badge>
              ) : (
                <Badge variant="success" dot className="text-[10px] h-5">
                  {status.next_run_time ? '等待下轮' : '巡检中'}
                </Badge>
              )}
            </div>

            <div className="flex items-center gap-1.5">
              <span className="text-muted-foreground text-[11px]">下次轮询:</span>
              <span className="font-mono text-foreground font-semibold text-xs">
                {status.is_running && !status.is_paused
                  ? status.next_run_time ? formatMinutesSeconds(status.countdown_seconds) : '本轮执行中'
                  : '--:--'}
              </span>
            </div>

            <div className="flex items-center gap-1.5">
              <span className="text-muted-foreground text-[11px]">今日调价:</span>
              <span className="font-mono text-primary font-semibold text-xs">
                {status.total_repriced} 次
              </span>
            </div>
          </div>

          {/* Quick Engine Actions */}
          <div className="flex items-center gap-1.5">
            {!status.is_running ? (
              <Button
                variant="default"
                size="sm"
                onClick={onStartReprice}
                disabled={stores.length === 0}
                loading={loadingAction}
                className="gap-1.5 text-xs h-8"
              >
                <Play className="h-3 w-3 fill-current" />
                <span>{overview ? '批量启动巡检' : '启动巡检'}</span>
              </Button>
            ) : (
              <>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={onPauseReprice}
                  disabled={!overview && status.is_paused && (status.membership_verification_required || status.verification_required)}
                  loading={loadingAction}
                  className="gap-1.5 text-xs h-8"
                >
                  {status.is_paused ? (
                    <>
                      <Play className="h-3 w-3 fill-current" />
                      <span>{overview ? '全部恢复' : '恢复'}</span>
                    </>
                  ) : (
                    <>
                      <Pause className="h-3 w-3 fill-current" />
                      <span>{overview ? '全部暂停' : '暂停'}</span>
                    </>
                  )}
                </Button>
                <Button
                  variant="destructive"
                  size="sm"
                  onClick={onStopReprice}
                  loading={loadingAction}
                  className="gap-1.5 text-xs h-8"
                >
                  <Square className="h-3 w-3 fill-current" />
                  <span>{overview ? '全部停止' : '停止'}</span>
                </Button>
              </>
            )}
          </div>

          {/* Windows-style Window Controls on the right */}
          <WindowsControls />
        </div>
      </div>
    </header>
  )
}
