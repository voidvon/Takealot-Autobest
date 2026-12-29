import { createContext, useContext, useLayoutEffect, useState, type ReactNode } from 'react'
import { createWorkspaceApi, type WorkspaceApi } from './client'

const WorkspaceContext = createContext<WorkspaceApi | null>(null)

export function WorkspaceProvider({ id, children }: { id: string; children: ReactNode }) {
  const [client, setClient] = useState<WorkspaceApi>()
  useLayoutEffect(() => {
    const controller = new AbortController()
    setClient(createWorkspaceApi(id, controller.signal))
    return () => controller.abort()
  }, [id])
  if (client?.storeId !== id) return null
  return <WorkspaceContext.Provider value={client}>{children}</WorkspaceContext.Provider>
}

export function useWorkspaceApi() {
  const client = useContext(WorkspaceContext)
  if (!client) throw new Error('工作台缺少店铺上下文')
  return client
}
