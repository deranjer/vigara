import { atom } from 'jotai'
import { atomWithStorage, createJSONStorage } from 'jotai/utils'

type StoredScope = string[] | string | null
const storage = createJSONStorage<StoredScope>(() => {
  try { return window.localStorage } catch { return sessionStorageFallback }
})
const memory = new Map<string, string>()
const sessionStorageFallback = {
  getItem: (key: string) => memory.get(key) ?? null,
  setItem: (key: string, value: string) => { memory.set(key, value) },
  removeItem: (key: string) => { memory.delete(key) },
} as Storage

const allDevices: string[] = []
const storedScopeAtom = atomWithStorage<StoredScope>('vigara.deviceScope', allDevices, storage, { getOnInit: true })

export const deviceScopeAtom = atom(
  (get) => {
    const scope = get(storedScopeAtom)
    // Older browser preferences store a single agent ID.
    return Array.isArray(scope) ? scope : typeof scope === 'string' && scope ? [scope] : allDevices
  },
  (_get, set, scope: string[]) => set(storedScopeAtom, scope),
)

export function matchesDevice(scope: readonly string[], agentId: string) {
  return scope.length === 0 || scope.includes(agentId)
}
