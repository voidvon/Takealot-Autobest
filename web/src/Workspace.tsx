import { BrowserSessions } from './components/session/BrowserSessions'
import { AntBrowserHeaderButton } from './components/antbrowser/AntBrowserHeaderButton'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api as management } from './api/client'
import { useWorkspaceApi } from './api/workspace'
import type { EngineStatus, Store, StoreSummary, AccountStatus, UpdateInfo } from './types'
import { workspaceHash } from './lib/routes'
import { toast } from './components/ui/use-toast'
import { Header } from './components/layout/Header'
import { Sidebar, type TabId } from './components/layout/Sidebar'
import { DashboardTab } from './components/dashboard/DashboardTab'
import { RepricerTab } from './components/repricer/RepricerTab'
import { CatalogTab } from './components/catalog/CatalogTab'
import { SalesTab } from './components/sales/SalesTab'
import { FollowTab } from './components/follow/FollowTab'
import { SettingsTab } from './components/settings/SettingsTab'

interface WorkspaceProps {
  activeTab: TabId
  stores: StoreSummary[]
  refreshList: () => Promise<void>
  accountStatus: AccountStatus | null
  version: string
  updateInfo: UpdateInfo | null
  darkMode: boolean
  onToggleDarkMode: () => void
  onOpenAccount: () => void
  onOpenUpdate: () => void
  onCheckUpdate: () => Promise<void>
  onCreate: () => void
}

export default function Workspace({
  activeTab, stores, refreshList, accountStatus, version, updateInfo,
  darkMode, onToggleDarkMode, onOpenAccount, onOpenUpdate, onCheckUpdate, onCreate,
}: WorkspaceProps) {
  const api = useWorkspaceApi()
  const currentStoreId = api.storeId
  const summary = stores.find(row => row.id === currentStoreId)
  const chooseStore = api.overview && (activeTab === 'catalog' || activeTab === 'follow')
  const isStandaloneInstance = !api.overview
    && !(window as any).go?.main?.App
    && (() => {
      try {
        return sessionStorage.getItem('takealot_management_host') !== '1'
      } catch {
        return true
      }
    })()
  useEffect(() => {
    const original = document.title
    document.title = summary ? `${summary.name} · 工作台 · Takealot` : '跨店汇总 · Takealot'
    return () => { document.title = original }
  }, [summary?.name])
  const [loadingAction, setLoadingAction] = useState(false)
  const [currentStore, setCurrentStore] = useState<Store>()
  const [detailError, setDetailError] = useState('')
  const [revision, setRevision] = useState(0)
  const needsDetail = currentStoreId !== 'all' && activeTab === 'settings'

  useEffect(() => {
    if (!needsDetail) {
      setCurrentStore(undefined)
      return
    }
    const controller = new AbortController()
    setDetailError('')
    management.getStoreDetail(currentStoreId, controller.signal).then(({ store }) => {
      if (controller.signal.aborted) return
      if (store.id !== currentStoreId) throw new Error('返回的店铺信息不匹配')
      setCurrentStore(store)
    }).catch(err => {
      if (!controller.signal.aborted) setDetailError(err.message)
    })
    return () => controller.abort()
  }, [currentStoreId, needsDetail, revision])

  const loadStores = async () => {
    if (api.signal.aborted) return
    setRevision(prev => prev + 1)
    await refreshList()
  }

  const handleSelectTab = (tab: TabId) => { if (!api.signal.aborted) window.location.hash = workspaceHash(currentStoreId, tab) }

  // Engine status
  const [status, setStatus] = useState<EngineStatus>({
    is_running: summary?.status.is_running ?? false,
    is_paused: summary?.status.is_paused ?? false,
    verification_required: summary?.status.verification_required,
    membership_verification_required: summary?.status.membership_verification_required,
    total_checked: 0,
    total_repriced: 0,
    countdown_seconds: 0,
    last_run_time: '',
  })

  const statusRequest = useRef(0)
  const refreshStatus = useCallback(async () => {
    const sequence = ++statusRequest.current
    try {
      const next = await api.getRepriceStatus()
      if (sequence === statusRequest.current && next.store_id === api.storeId) setStatus(next)
    } catch {
      // Keep the last known status until the next poll.
    }
  }, [api])

  useEffect(() => {
    refreshStatus()
    const refresh = () => { if (!document.hidden) refreshStatus() }
    const timer = setInterval(refresh, 15000)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [refreshStatus])

  // 本地实时每秒倒计时
  useEffect(() => {
    if (!status.is_running || status.is_paused || status.countdown_seconds <= 0) return

    const tickTimer = setInterval(() => {
      setStatus((prev) => {
        if (!prev.is_running || prev.is_paused || prev.countdown_seconds <= 0) return prev
        return {
          ...prev,
          countdown_seconds: Math.max(0, prev.countdown_seconds - 1),
        }
      })
    }, 1000)

    return () => clearInterval(tickTimer)
  }, [status.is_running, status.is_paused, status.countdown_seconds])

  async function control(action: 'start' | 'pause' | 'stop', batch = api.overview) {
    if (loadingAction || api.signal.aborted) return
    if (action === 'start' && !stores.length) {
      onCreate()
      return
    }
    if (action === 'start' && !accountStatus?.eligible) {
      onOpenAccount()
      return
    }
    if (!batch && action === 'start' && !summary?.api_configured) {
      handleSelectTab('settings')
      toast.info('请先配置店铺 API 授权', summary?.name)
      return
    }
    setLoadingAction(true)
    ++statusRequest.current
    try {
      if (batch) {
        const res = await api.batchReprice(action, !status.is_paused)
        toast.info('批量巡检操作结果', res.results.join('\n') || '没有可操作的店铺')
      } else {
        const res = await (action === 'pause' ? api.pauseReprice(!status.is_paused)
          : action === 'start' ? api.startReprice() : api.stopReprice())
        if (!res.success) toast.error('巡检操作失败', res.message)
      }
      await Promise.all([refreshStatus(), refreshList()])
    } catch (err) {
      if (!api.signal.aborted) toast.error('巡检操作失败', err instanceof Error ? err.message : undefined)
    } finally {
      setLoadingAction(false)
    }
  }

  return (
    <>
      {/* Top Header with Single-Store Identity & Engine Actions */}
      <Header
        version={version}
        status={status}
        standaloneInstance={isStandaloneInstance}
        sessionControl={
          <>
            <AntBrowserHeaderButton
              storeName={summary?.name}
              eligible={!!accountStatus?.eligible}
              standaloneInstance={isStandaloneInstance}
            />
            <BrowserSessions stores={stores} currentStoreId={currentStoreId} eligible={!!accountStatus?.eligible} />
          </>
        }
        onStartReprice={() => control('start')}
        onPauseReprice={() => control('pause')}
        onStopReprice={() => control('stop')}
        loadingAction={loadingAction}
        stores={stores}
        currentStoreId={currentStoreId}
        updateInfo={updateInfo}
        onOpenUpdate={onOpenUpdate}
      />

      {/* Main Layout: Sidebar + Tab Content */}
      <div className="flex-1 min-h-0 flex flex-col md:flex-row w-full max-w-[1680px] mx-auto overflow-hidden">
        <Sidebar
          storeName={summary?.name}
          storeGroup={summary?.group}
          currentStoreId={currentStoreId}
          activeTab={activeTab}
          onSelectTab={handleSelectTab}
          accountStatus={accountStatus}
          onOpenAccount={onOpenAccount}
          darkMode={darkMode}
          onToggleDarkMode={onToggleDarkMode}
        />

        {/* Tab Content Area: keyed with currentStoreId so switching store resets and reloads views cleanly */}
        <main key={`${activeTab}-${currentStoreId}`} className="flex-1 min-h-0 h-full p-4 sm:p-6 lg:p-8 overflow-y-auto min-w-0">
          {summary && !summary.api_configured && activeTab !== 'settings' && (
            <div className="mb-5 break-words rounded-lg border bg-muted/40 px-4 py-3 text-sm">
              {summary.name} 尚未配置卖家 API，仅可查看本地数据。
              <a className="ml-2 text-primary hover:underline" href={workspaceHash(summary.id, 'settings')}>前往店铺设置</a>
            </div>
          )}
          {chooseStore && (
            <section className="space-y-4">
              <h2 className="text-xl font-semibold">请选择店铺查看{activeTab === 'catalog' ? '官方商品与库存' : '批量跟卖与队列'}</h2>
              <div className="flex flex-wrap gap-3">
                {stores.map(row => (
                  <a key={row.id} className="rounded-lg border bg-card px-4 py-3 hover:border-primary" href={workspaceHash(row.id, activeTab)}>
                    {row.name} <span className="text-muted-foreground text-xs">{row.group || row.id}</span>
                  </a>
                ))}
                {!stores.length && <a className="text-primary" href="#/">返回管理中心新建店铺</a>}
              </div>
            </section>
          )}
          {needsDetail && !currentStore && <p role="status">{detailError || '正在加载店铺配置…'}</p>}
          {activeTab === 'dashboard' && (
            <DashboardTab
              onNavigate={handleSelectTab}
              onStartReprice={() => control('start')}
              isRunning={status.is_running}
              isPaused={status.is_paused}
            />
          )}

          {activeTab === 'repricer' && <RepricerTab />}

          {activeTab === 'catalog' && !chooseStore && <CatalogTab />}

          {activeTab === 'sales' && <SalesTab storeName={summary?.name} />}

          {activeTab === 'follow' && !chooseStore && <FollowTab onNavigateLogs={() => handleSelectTab('repricer')} />}

          {activeTab === 'settings' && (!needsDetail || currentStore) && (
            <SettingsTab
              currentStore={currentStore}
              standaloneInstance={isStandaloneInstance}
              onRefreshStores={loadStores}
              onOpenAddStore={api.overview ? onCreate : undefined}
              version={version}
              updateInfo={updateInfo}
              onOpenUpdate={onOpenUpdate}
              onCheckUpdate={onCheckUpdate}
            />
          )}
        </main>
      </div>

    </>
  )
}
