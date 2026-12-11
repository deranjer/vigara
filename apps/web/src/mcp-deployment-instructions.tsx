import { useEffect, useState } from 'react'
import { Alert, Button, Card, Group, Stack, Text, Textarea, Title } from '@mantine/core'

const endpoint = '/api/mcp/deployment-instructions'
const maxLength = 4000

async function requestInstructions(options: RequestInit): Promise<string> {
  const response = await fetch(endpoint, { credentials: 'same-origin', ...options })
  if (!response.ok) throw new Error('Deployment instructions request failed.')
  const result = await response.json() as { instructions?: unknown }
  if (typeof result.instructions !== 'string') throw new Error('Unexpected deployment instructions response.')
  return result.instructions
}

export function McpDeploymentInstructions() {
  const [saved, setSaved] = useState<string>()
  const [text, setText] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [savedNotice, setSavedNotice] = useState(false)
  const tooLong = Array.from(text).length > maxLength

  useEffect(() => {
    const controller = new AbortController()
    void requestInstructions({ signal: controller.signal })
      .then((instructions) => {
        if (controller.signal.aborted) return
        setSaved(instructions)
        setText(instructions)
      })
      .catch(() => {
        if (!controller.signal.aborted) setError('Could not load deployment instructions. Reload this page to try again.')
      })
    return () => controller.abort()
  }, [])

  async function save() {
    setSaving(true)
    setError('')
    try {
      const instructions = await requestInstructions({
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ instructions: text }),
      })
      setSaved(instructions)
      setText(instructions)
      setSavedNotice(true)
    } catch {
      setError('Could not save deployment instructions. Try again.')
    } finally {
      setSaving(false)
    }
  }

  return <Card withBorder radius="md" padding="lg"><Stack gap="md">
    <Title order={3}>Deployment instructions</Title>
    {error && <Alert color="red" role="alert">{error}</Alert>}
    <Textarea
      aria-label="Deployment instructions"
      description="Guide AI assistants with Compose conventions such as container names and data paths. These instructions are shared with MCP connections that can manage stacks. Leave blank to clear them."
      placeholder="Use descriptive container names and place new persistent bind mounts under /mnt/data/<service-name>."
      value={text}
      onChange={(event) => { setText(event.currentTarget.value); setSavedNotice(false); setError('') }}
      error={tooLong ? 'Use 4,000 characters or fewer.' : undefined}
      disabled={saved === undefined || saving}
      autosize
      minRows={4}
      maxRows={12}
    />
    <Group>
      <Button onClick={() => void save()} disabled={saved === undefined || text === saved || tooLong} loading={saving}>Save instructions</Button>
      {savedNotice && <Text size="sm" role="status">Deployment instructions saved.</Text>}
    </Group>
  </Stack></Card>
}
