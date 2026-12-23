import { useState } from 'react'
import { Alert, Badge, Button, Group, Modal, NumberInput, Select, SimpleGrid, Stack, Text, TextInput } from '@mantine/core'
import { alertsChangedEvent, metricLabels, type AlertRule, type RuleConfig, type Severity } from './alerts-utils'
import type { Device } from './device-types'
import { formatMetric, metricSource, unitLabel } from './metric-utils'

export type MetricTarget = { name: string; unit: string; displayName?: string; labels?: Record<string, string>; value?: number }
type DeviceTarget = Pick<Device, 'id' | 'name' | 'source'>

const operators = [
  { value: 'gt', label: 'Above' },
  { value: 'gte', label: 'At or above' },
  { value: 'lt', label: 'Below' },
  { value: 'lte', label: 'At or below' },
]

export function MetricAlert({ device, metric, rule, onClose, onSaved }: {
  device: DeviceTarget; metric: MetricTarget; rule?: AlertRule; onClose: () => void; onSaved: () => void
}) {
  const [name, setName] = useState(rule?.name ?? `${metric.displayName ?? metricLabels[metric.name] ?? metric.name.replaceAll('_', ' ')} on ${device.name}`.slice(0, 120))
  const [operator, setOperator] = useState(rule?.config.operator ?? 'gte')
  const [threshold, setThreshold] = useState<string | number>(rule ? rule.config.threshold ?? 0 : '')
  const [minutes, setMinutes] = useState<string | number>((rule?.config.sustainSeconds ?? 0) / 60)
  const [severity, setSeverity] = useState<Severity>(rule?.severity ?? 'warning')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const unit = unitLabel(metric.unit)
  const minThreshold = metric.name.startsWith('snmp_custom_') ? undefined : 0
  const sustain = Math.round(Number(minutes) * 60)
  const canSave = name.trim() && threshold !== '' && Number.isFinite(Number(threshold)) && (minThreshold === undefined || Number(threshold) >= minThreshold)
    && minutes !== '' && sustain >= 0 && sustain + (rule?.config.graceSeconds ?? 0) <= 86400

  async function save() {
    if (!canSave || saving) return
    setSaving(true)
    setError('')
    const config: RuleConfig = {
      ...rule?.config, deviceId: device.id, metric: metric.name, labels: metric.labels, exactLabels: true,
      operator, threshold: Number(threshold), sustainSeconds: sustain,
    }
    try {
      const response = await fetch(rule ? `/api/alerts/rules/${encodeURIComponent(rule.id)}` : '/api/alerts/rules', {
        method: rule ? 'PUT' : 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: name.trim(), severity, config, ...(rule ? {} : { kind: 'threshold' }) }),
      })
      if (!response.ok) throw new Error((await response.text()).trim() || 'Could not save the alert rule.')
      window.dispatchEvent(new Event(alertsChangedEvent))
      onSaved()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the alert rule.')
    } finally {
      setSaving(false)
    }
  }

  return <Modal opened onClose={onClose} title={rule ? 'Edit metric alert' : 'Create metric alert'} size="lg"
    closeOnEscape={!saving} closeOnClickOutside={!saving} withCloseButton={!saving}>
    <Stack component="form" gap="md" onSubmit={(event) => { event.preventDefault(); void save() }}>
      <Stack gap={6}>
        <Group gap="xs"><Text fw={600}>{device.name}</Text><Badge variant="light">{device.source === 'synology-snmp' ? 'SNMP' : metricSource(metric.name)}</Badge></Group>
        <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>{metric.name}</Text>
        {Object.entries(metric.labels ?? {}).map(([key, value]) => <Text key={key} size="xs" c="dimmed" style={{ overflowWrap: 'anywhere' }}>{key} = {value}</Text>)}
        {metric.value !== undefined && <Text size="sm" c="dimmed">Selected value {formatMetric(metric.value, metric.unit, undefined, metric.name)}</Text>}
      </Stack>
      {error && <Alert color="red">{error}</Alert>}
      <TextInput label="Rule name" value={name} onChange={(event) => setName(event.currentTarget.value)} maxLength={120} required />
      <SimpleGrid cols={{ base: 1, xs: 2 }} spacing="sm">
        <Select label="Alert when the value is" data={operators} value={operator} onChange={(value) => value && setOperator(value)} allowDeselect={false} />
        <NumberInput label={unit ? `Threshold (${unit})` : 'Threshold'} value={threshold} onChange={setThreshold} min={minThreshold} required />
        <NumberInput label="For at least (minutes)" description="Use 0 to alert on one sample."
          inputWrapperOrder={['label', 'input', 'description', 'error']} value={minutes} onChange={setMinutes} min={0} max={1440} required />
        <Select label="Severity" data={[{ value: 'warning', label: 'Warning' }, { value: 'critical', label: 'Critical' }]} value={severity}
          onChange={(value) => value && setSeverity(value as Severity)} allowDeselect={false} />
      </SimpleGrid>
      <Group justify="flex-end">
        <Button variant="default" onClick={onClose} disabled={saving}>Cancel</Button>
        <Button type="submit" loading={saving} disabled={!canSave}>{rule ? 'Save rule' : 'Create alert rule'}</Button>
      </Group>
    </Stack>
  </Modal>
}
