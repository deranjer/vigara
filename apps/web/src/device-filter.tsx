import { useState } from 'react'
import { Button, Checkbox, Group, MultiSelect, Popover, Stack, Text, TextInput } from '@mantine/core'
import { IconChevronDown, IconSearch } from '@tabler/icons-react'
import { useAtom } from 'jotai'
import { deviceScopeAtom } from './scope'

export function DeviceFilter({ devices, toolbar = false }: { devices: ReadonlyMap<string, string>; toolbar?: boolean }) {
  const [scope, setScope] = useAtom(deviceScopeAtom)
  const [search, setSearch] = useState('')
  const options = new Map(devices)
  for (const id of scope) {
    if (!options.has(id)) options.set(id, 'Unknown device')
  }
  const data = Array.from(options, ([value, label]) => ({ value, label })).sort((a, b) => a.label.localeCompare(b.label))

  if (toolbar) {
    const summary = scope.length === 0 ? 'All devices' : scope.length === 1 ? options.get(scope[0]) : `${scope.length} devices selected`
    const query = search.trim().toLocaleLowerCase()
    const visible = data.filter(({ label }) => label.toLocaleLowerCase().includes(query))

    return <div className="vg-device-filter">
      <Popover position="bottom-start" width="target" trapFocus returnFocus onClose={() => setSearch('')}>
        <Popover.Target>
          <Button fullWidth variant="default" size="xs" fw={400} justify="space-between" rightSection={<IconChevronDown size={14} aria-hidden="true" />} aria-label={`Filter by device, ${summary}`} title={summary}>
            <Text span size="xs" truncate>{summary}</Text>
          </Button>
        </Popover.Target>
        <Popover.Dropdown p="xs" aria-label="Filter by device">
          <Stack gap="xs">
            <TextInput size="xs" aria-label="Search devices" placeholder="Search devices" leftSection={<IconSearch size={14} />} data-autofocus value={search} onChange={(event) => setSearch(event.currentTarget.value)} />
            <Stack gap="xs" className="vg-device-filter-options">
              {visible.map(({ value, label }) => {
                const checked = scope.includes(value)
                return <Checkbox key={value} size="xs" label={label} checked={checked} onChange={() => setScope(checked ? scope.filter((id) => id !== value) : [...scope, value])} />
              })}
              {!visible.length && <Text size="xs" c="dimmed">No devices found</Text>}
            </Stack>
            <Group justify="flex-end">
              <Button size="compact-xs" variant="subtle" disabled={!scope.length} onClick={() => setScope([])}>Clear selection</Button>
            </Group>
          </Stack>
        </Popover.Dropdown>
      </Popover>
    </div>
  }

  return <MultiSelect
    label="Devices"
    placeholder={scope.length ? undefined : 'All devices'}
    clearButtonProps={{ 'aria-label': 'Clear device filter' }}
    clearable searchable
    nothingFoundMessage="No devices found"
    data={data}
    value={scope}
    onChange={setScope}
  />
}
