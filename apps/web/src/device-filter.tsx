import { MultiSelect } from '@mantine/core'
import { useAtom } from 'jotai'
import { deviceScopeAtom } from './scope'

export function DeviceFilter({ devices, toolbar = false }: { devices: ReadonlyMap<string, string>; toolbar?: boolean }) {
  const [scope, setScope] = useAtom(deviceScopeAtom)
  const options = new Map(devices)
  for (const id of scope) {
    if (!options.has(id)) options.set(id, 'Unknown device')
  }
  const data = Array.from(options, ([value, label]) => ({ value, label })).sort((a, b) => a.label.localeCompare(b.label))

  return <MultiSelect
    aria-label={toolbar ? 'Filter by device' : undefined}
    label={toolbar ? undefined : 'Devices'}
    className={toolbar ? 'vg-device-filter' : undefined}
    size={toolbar ? 'xs' : undefined}
    placeholder={scope.length ? undefined : 'All devices'}
    clearButtonProps={{ 'aria-label': 'Clear device filter' }}
    clearable searchable
    nothingFoundMessage="No devices found"
    data={data}
    value={scope}
    onChange={setScope}
  />
}
