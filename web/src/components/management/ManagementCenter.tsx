import { useState, type CSSProperties } from 'react'
import {
  Activity, ArrowRight, ChartNoAxesCombined, ExternalLink, KeyRound, Moon, Plus,
  RefreshCw, Search, Settings, Store, Sun, UserRound,
} from 'lucide-react'
import type { StoreSummary } from '../../types'
import { workspaceHash } from '../../lib/routes'
import { cn } from '../../lib/utils'
import { WindowControls } from '../layout/WindowControls'
import { WindowsControls } from '../layout/WindowsControls'
import { Badge } from '../ui/badge'
import { toast } from '../ui/use-toast'
import { Button } from '../ui/button'
import { Card } from '../ui/card'
import { Dialog } from '../ui/dialog'
import { Input } from '../ui/input'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../ui/table'
import { filterStores, storeFilters, type StoreFilter } from './storeFilters'

interface ManagementCenterProps {
  stores: StoreSummary[] | null
  error: string
  version: string
  hasUpdate: boolean
  darkMode: boolean
  onToggleDarkMode: () => void
  onOpenAccount: () => void
  onOpenUpdate: () => void
  onRefresh: () => void
  onCreate: () => void
  onEdit: (store: StoreSummary) => void
}

const cards = [
  { key: 'all', icon: Store, color: 'text-primary bg-primary/10' },
  { key: 'running', icon: Activity, color: 'text-emerald-700 dark:text-emerald-400 bg-emerald-500/10' },
  { key: 'pending', icon: KeyRound, color: 'text-amber-700 dark:text-amber-400 bg-amber-500/10' },
] as const

export function ManagementCenter({
  stores, error, version, hasUpdate, darkMode, onToggleDarkMode,
  onOpenAccount, onOpenUpdate, onRefresh, onCreate, onEdit,
}: ManagementCenterProps) {
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<StoreFilter>('all')
  const [settings, setSettings] = useState(false)
  const visible = filterStores(stores ?? [], filter, query)
  const noDrag = { '--wails-draggable': 'no-drag', WebkitAppRegion: 'no-drag' } as CSSProperties

  return (
    <>
      <header
        className="flex h-14 shrink-0 items-center gap-3 border-b bg-card px-4 sm:px-6 select-none"
        style={{ '--wails-draggable': 'drag', WebkitAppRegion: 'drag' } as CSSProperties}
        onDoubleClick={() => (window as any).runtime?.WindowToggleMaximise?.()}
      >
        <WindowControls />
        <div className="flex size-8 items-center justify-center shrink-0 rounded-lg bg-primary font-black text-primary-foreground">T</div>
        <div className="hidden sm:flex items-center gap-3 text-sm">
          <strong>Takealot 掌柜</strong>
          <span className="border-l pl-3 text-muted-foreground">管理中心</span>
        </div>
        <nav className="ml-auto flex items-center gap-1" style={noDrag} onDoubleClick={e => e.stopPropagation()}>
          <Button variant="ghost" size="sm" asChild>
            <a href={workspaceHash('all')}><ChartNoAxesCombined />跨店汇总</a>
          </Button>
          <Button variant="ghost" size="sm" onClick={onOpenAccount} aria-label="会员">
            <UserRound /><span className="hidden sm:inline">会员</span>
          </Button>
          <Button variant="ghost" size="sm" onClick={() => setSettings(true)} aria-label="全局设置">
            <Settings /><span className="hidden sm:inline">全局设置</span>
            {hasUpdate && <span className="size-2 rounded-full bg-primary" title="有新版本" />}
          </Button>
          <WindowsControls />
        </nav>
      </header>
      <main className="flex-1 overflow-y-auto bg-slate-50 dark:bg-background">
        <div className="mx-auto max-w-[1240px] px-4 py-6 sm:px-8 sm:py-9 space-y-6">
          <div className="flex items-center justify-between gap-3 flex-wrap">
            <div>
              <h1 className="text-xl sm:text-2xl font-bold tracking-tight">全部 Takealot</h1>
              <p className="text-sm text-muted-foreground mt-1">管理店铺授权，查看自动跟价状态</p>
            </div>
            <Button onClick={onCreate}><Plus />新建 Takealot</Button>
          </div>
          {error && (
            <div role="alert" className="flex items-center justify-between gap-2 rounded-lg border border-destructive/30 bg-destructive/5 p-3 text-sm">
              {error}<Button size="sm" variant="outline" onClick={onRefresh}>重试</Button>
            </div>
          )}
          {!stores ? (
            !error && <div role="status" className="py-16 text-center text-sm text-muted-foreground">正在加载店铺…</div>
          ) : !stores.length ? (
            <Card className="flex flex-col items-center text-center px-6 py-16">
              <div className="rounded-2xl bg-primary/10 text-primary p-4 mb-4"><Store className="size-8" /></div>
              <h2 className="font-semibold text-lg">还没有 Takealot 店铺</h2>
              <p className="text-sm text-muted-foreground mt-1 mb-5">为第一家店铺起个别名，稍后再配置卖家 API。</p>
              <Button onClick={onCreate}><Plus />创建第一家店铺</Button>
            </Card>
          ) : (
            <>
              <div className="grid grid-cols-3 gap-2 sm:gap-4" role="group" aria-label="按店铺状态筛选">
                {cards.map(({ key, icon: Icon, color }) => (
                  <button
                    key={key} aria-pressed={filter === key} onClick={() => setFilter(key)}
                    className={cn('flex items-center justify-between gap-1 text-left rounded-xl border bg-card p-3 sm:px-5 sm:py-4 shadow-sm transition-colors hover:border-primary/60',
                      filter === key && 'border-primary/60 bg-primary/5')}
                  >
                    <span>
                      <span className="block text-xs sm:text-sm font-medium text-muted-foreground">{storeFilters[key].label}</span>
                      <span className="block mt-1 text-2xl sm:text-3xl font-semibold tabular-nums">{stores.filter(storeFilters[key].matches).length}</span>
                    </span>
                    <span className={cn('hidden sm:flex rounded-xl p-2.5', color)}><Icon className="size-5" /></span>
                  </button>
                ))}
              </div>
              <Card className="overflow-hidden">
                <div className="flex items-center gap-2 p-3 sm:px-5 sm:py-4 border-b">
                  <div className="relative flex-1 max-w-sm">
                    <Search className="absolute left-3 top-2.5 size-4 text-muted-foreground pointer-events-none" />
                    <Input type="search" aria-label="搜索店铺名称或分组" placeholder="搜索店铺名称或分组"
                      value={query} onChange={e => setQuery(e.target.value)} className="pl-9 text-sm" />
                  </div>
                  <select className="ml-auto h-9 rounded-md border bg-background px-2 text-xs sm:text-sm shadow-sm"
                    value={filter} onChange={e => setFilter(e.target.value as StoreFilter)} aria-label="状态筛选">
                    {Object.entries(storeFilters).map(([key, item]) => (
                      <option key={key} value={key}>{key === 'all' ? '全部状态' : item.label}</option>
                    ))}
                  </select>
                  <Button size="icon" variant="outline" onClick={onRefresh} title="刷新店铺列表" aria-label="刷新店铺列表"><RefreshCw /></Button>
                </div>
                <Table className="md:table-fixed">
                  <TableHeader className="hidden md:table-header-group bg-muted/40 text-xs">
                    <TableRow>
                      <TableHead className="pl-5">店铺 / 分组</TableHead>
                      <TableHead className="w-[19%]">API 授权</TableHead>
                      <TableHead className="w-[19%]">自动跟价</TableHead>
                      <TableHead className="w-64 text-right pr-5">操作</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {visible.map(store => (
                      <TableRow key={store.id} className="max-md:grid max-md:grid-cols-2 max-md:p-2">
                        <TableCell className="pl-5 py-4 max-md:col-span-2 max-md:p-3">
                          <div className="flex items-center gap-3">
                            <span aria-hidden="true" className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-primary/10 text-primary font-semibold">
                              {Array.from(store.name)[0]?.toUpperCase()}
                            </span>
                            <div className="min-w-0">
                              <div className="truncate font-semibold" title={store.name}>{store.name}</div>
                              <div className="truncate text-xs text-muted-foreground mt-1" title={store.group}>{store.group || '未分组'}</div>
                            </div>
                          </div>
                        </TableCell>
                        <TableCell>
                          <span className="md:hidden block mb-1 text-xs text-muted-foreground">API 授权</span>
                          <Badge dot variant={store.api_configured ? 'success' : 'warning'}>{store.api_configured ? '已配置' : '待配置'}</Badge>
                        </TableCell>
                        <TableCell>
                          <span className="md:hidden block mb-1 text-xs text-muted-foreground">自动跟价</span>
                          {!store.status.is_running ? <Badge dot variant="secondary">已停止</Badge>
                            : store.status.is_paused ? <Badge dot variant="warning">
                              {store.status.membership_verification_required ? '等待会员验证' : store.status.verification_required ? '等待网页验证' : '已暂停'}
                            </Badge>
                              : <Badge dot variant="success">运行中</Badge>}
                        </TableCell>
                        <TableCell className="pr-5 max-md:col-span-2">
                          <div className="flex items-center justify-end gap-2">
                            <Button variant="ghost" size="sm" onClick={() => onEdit(store)}>配置</Button>
                            <Button variant="outline" size="sm" asChild>
                              <a href={workspaceHash(store.id)} target="_blank" rel="noopener noreferrer"
                                title="在浏览器中另开本地工作台" aria-label={`另开 ${store.name} 的本地工作台`}
                                onClick={event => {
                                  const app = (window as any).go?.main?.App
                                  if (!app?.OpenStoreWorkspace) return
                                  event.preventDefault()
                                  app.OpenStoreWorkspace(store.id).catch((error: unknown) =>
                                    toast.error('无法打开工作台', String(error)))
                                }}>
                                <ExternalLink />另开
                              </a>
                            </Button>
                            <Button size="sm" asChild>
                              <a href={workspaceHash(store.id)}>进入工作台<ArrowRight /></a>
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
                {!visible.length && (
                  <div className="py-12 text-center text-sm text-muted-foreground">
                    没有匹配的店铺
                    <Button variant="link" size="sm" onClick={() => { setQuery(''); setFilter('all') }}>显示全部</Button>
                  </div>
                )}
                <div className="border-t px-5 py-3 text-xs text-muted-foreground" role="status">
                  显示 {visible.length} / {stores.length} 家店铺
                </div>
              </Card>
            </>
          )}
        </div>
      </main>
      <Dialog open={settings} onOpenChange={setSettings} title="全局设置" description="外观和软件版本适用于全部店铺。" maxWidth="sm">
        <div className="flex items-center justify-between text-sm">
          外观
          <Button size="sm" variant="outline" onClick={onToggleDarkMode}>
            {darkMode ? <Sun /> : <Moon />}{darkMode ? '切换至浅色' : '切换至深色'}
          </Button>
        </div>
        <div className="flex items-center justify-between text-sm">
          当前版本 v{version.replace(/^v/, '')}
          <Button size="sm" variant="outline" onClick={() => { setSettings(false); onOpenUpdate() }}>
            {hasUpdate ? '查看新版本' : '检查更新'}
          </Button>
        </div>
      </Dialog>
    </>
  )
}
