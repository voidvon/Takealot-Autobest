import { useEffect, useState } from 'react'
import { api } from './api/client'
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
  currentStoreId: string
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
  currentStoreId, activeTab, stores, refreshList, accountStatus, version, updateInfo,
  darkMode, onToggleDarkMode, onOpenAccount, onOpenUpdate, onCheckUpdate, onCreate,
}: WorkspaceProps) {
  const [loadingAction, setLoadingAction] = useState(false)
  const [currentStore, setCurrentStore] = useState<Store>()
  const [detailError, setDetailError] = useState('')
  const [revision, setRevision] = useState(0)
  const needsDetail = currentStoreId !== 'all' && ['settings', 'repricer', 'catalog'].includes(activeTab)

  useEffect(() => {
    if (!needsDetail) return
    const controller = new AbortController()
    setDetailError('')
    api.getStoreDetail(currentStoreId, controller.signal).then(({ store }) => {
      if (!controller.signal.aborted && store.id === currentStoreId) setCurrentStore(store)
    }).catch(err => {
      if (!controller.signal.aborted) setDetailError(err.message)
    })
    return () => controller.abort()
  }, [currentStoreId, needsDetail, revision])

  const loadStores = async () => {
    setRevision(prev => prev + 1)
    await refreshList()
  }

  const handleSelectTab = (tab: TabId) => { window.location.hash = workspaceHash(currentStoreId, tab) }
  const handleSelectStore = (id: string) => { window.location.hash = workspaceHash(id, activeTab) }

  // Engine status
  const [status, setStatus] = useState<EngineStatus>({
    is_running: false,
    is_paused: false,
    total_checked: 0,
    total_repriced: 0,
    countdown_seconds: 0,
    last_run_time: '',
  })

  useEffect(() => {
    api.getRepriceStatus().then(setStatus).catch(() => {})
  }, [currentStoreId])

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

  // 智能校准
  useEffect(() => {
    if (!status.is_running) return

    const syncCalibrate = () => {
      if (document.hidden) return
      api.getRepriceStatus().then((s) => {
        if (s) setStatus(s)
      }).catch(() => {})
    }

    const intervalTimer = setInterval(syncCalibrate, 15000)

    const handleVisibility = () => {
      if (!document.hidden) syncCalibrate()
    }
    document.addEventListener('visibilitychange', handleVisibility)

    return () => {
      clearInterval(intervalTimer)
      document.removeEventListener('visibilitychange', handleVisibility)
    }
  }, [status.is_running, currentStoreId])

  // Engine controls for active store
  const handleStartReprice = async () => {
    if (!accountStatus?.eligible) {
      onOpenAccount()
      return
    }

    setLoadingAction(true)
    try {
      const res = await api.startReprice()
      if (res.success) {
        setStatus((prev) => ({ ...prev, is_running: true, is_paused: false }))
        api.getRepriceStatus().then((s) => {
          if (s) setStatus(s)
        }).catch(() => {})
        await loadStores()
      } else {
        toast.error('启动调价失败', res.message || '未知错误')
      }
    } catch (e: any) {
      toast.error('启动调价失败', e.message)
    } finally {
      setLoadingAction(false)
    }
  }

  const handlePauseReprice = async () => {
    setLoadingAction(true)
    try {
      const res = await api.pauseReprice()
      if (res.success) {
        setStatus((prev) => ({ ...prev, is_paused: !prev.is_paused }))
        api.getRepriceStatus().then((s) => {
          if (s) setStatus(s)
        }).catch(() => {})
        await loadStores()
      }
    } catch (e: any) {
      toast.error('暂停操作失败', e.message)
    } finally {
      setLoadingAction(false)
    }
  }

  const handleStopReprice = async () => {
    setLoadingAction(true)
    try {
      const res = await api.stopReprice()
      if (res.success) {
        setStatus((prev) => ({ ...prev, is_running: false, is_paused: false, countdown_seconds: 0 }))
        await loadStores()
      }
    } catch (e: any) {
      toast.error('停止操作失败', e.message)
    } finally {
      setLoadingAction(false)
    }
  }

  return (
    <>
      {/* Top Header with Store Switcher & Engine Actions */}
      <Header
        version={version}
        status={status}
        onStartReprice={handleStartReprice}
        onPauseReprice={handlePauseReprice}
        onStopReprice={handleStopReprice}
        loadingAction={loadingAction}
        stores={stores}
        currentStoreId={currentStoreId}
        onSelectStore={handleSelectStore}
        onOpenAddStore={onCreate}
        updateInfo={updateInfo}
        onOpenUpdate={onOpenUpdate}
        onStartAllReprice={async () => {
          if (!accountStatus?.eligible) {
            onOpenAccount()
            return
          }
          try {
            const res = await api.startAllReprice()
            await loadStores()
            toast.success('已执行一键启动所有店铺巡检', res.results.join('\n'))
          } catch (e: any) {
            toast.error('一键启动失败', e.message)
          }
        }}
        onStopAllReprice={async () => {
          try {
            const res = await api.stopAllReprice()
            await loadStores()
            toast.warning('已执行一键停止所有店铺巡检', res.results.join('\n'))
          } catch (e: any) {
            toast.error('一键停止失败', e.message)
          }
        }}
      />

      {/* Main Layout: Sidebar + Tab Content */}
      <div className="flex-1 min-h-0 flex flex-col md:flex-row w-full max-w-[1680px] mx-auto overflow-hidden">
        <Sidebar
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
          {needsDetail && !currentStore && <p role="status">{detailError || '正在加载店铺配置…'}</p>}
          {activeTab === 'dashboard' && (
            <DashboardTab
              onNavigate={handleSelectTab}
              onStartReprice={handleStartReprice}
              isRunning={status.is_running}
            />
          )}

          {activeTab === 'repricer' && (!needsDetail || currentStore) && (
            <RepricerTab currentStore={currentStore} onRefreshStores={loadStores} />
          )}

          {activeTab === 'catalog' && (!needsDetail || currentStore) && <CatalogTab currentStore={currentStore} />}

          {activeTab === 'sales' && <SalesTab />}

          {activeTab === 'follow' && <FollowTab onNavigateLogs={() => handleSelectTab('repricer')} />}

          {activeTab === 'settings' && (!needsDetail || currentStore) && (
            <SettingsTab
              currentStore={currentStore}
              storeCount={stores.length}
              onRefreshStores={loadStores}
              onOpenAddStore={onCreate}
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
