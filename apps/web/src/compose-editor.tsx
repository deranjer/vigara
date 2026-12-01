import { useEffect, useId, useRef, useState } from 'react'
import { Button, Group, Stack, Text, useComputedColorScheme } from '@mantine/core'
import { useMediaQuery } from '@mantine/hooks'
import * as monaco from 'monaco-editor/esm/vs/editor/editor.api'
import 'monaco-editor/esm/vs/editor/editor.all'
import 'monaco-editor/esm/vs/basic-languages/yaml/yaml.contribution'
import './monaco-workers'
import { configureMonacoYaml } from 'monaco-yaml'
import composeSchema from './compose-spec.json'
import { indentation } from './compose-editor-utils'

const yaml = configureMonacoYaml(monaco, { enableSchemaRequest: false })

type Props = {
  stackId: string; path: string; value: string; original: string; compare: boolean
  baseline?: string; sourceLabel?: string
  composeFile: boolean; disabled: boolean; review?: boolean; onChange: (value: string) => void; onSave: () => void
}

export default function ComposeEditor({ stackId, path, value, original, compare, baseline = 'Saved version', sourceLabel = 'Your draft', composeFile, disabled, review = false, onChange, onSave }: Props) {
  const host = useRef<HTMLDivElement>(null)
  const models = useRef<{ draft: monaco.editor.ITextModel; saved: monaco.editor.ITextModel } | null>(null)
  const instance = useRef<monaco.editor.IStandaloneCodeEditor | monaco.editor.IStandaloneDiffEditor | null>(null)
  const callbacks = useRef({ onChange, onSave })
  callbacks.current = { onChange, onSave }
  const [expanded, setExpanded] = useState(false)
  const [tabMovesFocus, setTabMovesFocus] = useState(false)
  const theme = useComputedColorScheme('light')
  const editorId = useId()
  const phone = useMediaQuery('(max-width: 47.99em)') ?? false
  const inlineDiff = review && phone

  useEffect(() => {
    const language = /\.ya?ml$/i.test(path) ? 'yaml' : 'plaintext'
    const uri = (side: string) => monaco.Uri.from({ scheme: 'inmemory', path: '/stacks/' + stackId + '/' + (review ? `review/${editorId}/` : '') + side + '/' + path })
    const draft = monaco.editor.createModel('', language, uri('draft'))
    const saved = monaco.editor.createModel('', language, uri('saved'))
    draft.updateOptions(indentation); saved.updateOptions(indentation)
    models.current = { draft, saved }
    const subscription = draft.onDidChangeContent((event) => { if (!review && !event.isFlush) callbacks.current.onChange(draft.getValue()) })
    return () => { subscription.dispose(); draft.dispose(); saved.dispose(); models.current = null }
  }, [path, stackId, review, editorId])

  useEffect(() => {
    if (!models.current || review) return
    void yaml.update({ enableSchemaRequest: false, indentation: '  ', format: { enable: true }, schemas: composeFile ? [{
      uri: 'https://compose-spec.io/schema/compose-spec.json', schema: composeSchema,
      fileMatch: [models.current.draft.uri.toString(), models.current.saved.uri.toString()],
    }] : [] })
  }, [composeFile, path, stackId, review])

  useEffect(() => {
    if (!host.current || !models.current) return
    const options: monaco.editor.IStandaloneEditorConstructionOptions = {
      ...indentation, automaticLayout: true, minimap: { enabled: false }, fontSize: 14,
      scrollBeyondLastLine: false, wordWrap: 'on', ariaLabel: sourceLabel + ': ' + path,
      tabFocusMode: false, readOnly: review, padding: { top: 12, bottom: 12 },
    }
    const editor = compare
      ? monaco.editor.createDiffEditor(host.current, { ...options, originalEditable: false, renderSideBySide: !inlineDiff, useInlineViewWhenSpaceIsLimited: false, renderSideBySideInlineBreakpoint: 0, ignoreTrimWhitespace: false, originalAriaLabel: baseline + ': ' + path, modifiedAriaLabel: 'Your draft: ' + path })
      : monaco.editor.create(host.current, { ...options, model: models.current.draft })
    if (compare) (editor as monaco.editor.IStandaloneDiffEditor).setModel({ original: models.current.saved, modified: models.current.draft })
    const editable = compare ? (editor as monaco.editor.IStandaloneDiffEditor).getModifiedEditor() : editor as monaco.editor.IStandaloneCodeEditor
    editable.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => callbacks.current.onSave())
    const configuration = editable.onDidChangeConfiguration(() => setTabMovesFocus(editable.getOption(monaco.editor.EditorOption.tabFocusMode)))
    setTabMovesFocus(false)
    instance.current = editor
    return () => { configuration.dispose(); editor.dispose(); instance.current = null }
  }, [baseline, compare, inlineDiff, path, stackId, review, sourceLabel])

  useEffect(() => {
    const model = models.current?.draft
    if (model && model.getValue() !== value) model.setValue(value)
  }, [value, compare, path, stackId, review])
  useEffect(() => {
    const model = models.current?.saved
    if (model && model.getValue() !== original) model.setValue(original)
  }, [original, compare, path, stackId, review])
  useEffect(() => { instance.current?.updateOptions({ readOnly: disabled }) }, [disabled, compare, path, stackId, review])
  useEffect(() => { monaco.editor.setTheme(theme === 'dark' ? 'vs-dark' : 'vs') }, [theme])
  useEffect(() => {
    if (!expanded) return
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setExpanded(false) }
    window.addEventListener('keydown', escape)
    return () => window.removeEventListener('keydown', escape)
  }, [expanded])

  return <Stack gap="xs" className={expanded ? 'compose-editor compose-editor-expanded' : 'compose-editor'}>
    <Group justify="space-between"><Text size="sm" fw={600}>{compare ? (review ? (inlineDiff ? '− Previous lines · + Draft lines' : 'Side-by-side comparison') : `${baseline} ↔ Your draft · ${path}`) : `${sourceLabel} · ${path}`}</Text><Button size="xs" variant="default" onClick={() => setExpanded((current) => !current)}>{expanded ? 'Exit expanded view' : 'Expand editor'}</Button></Group>
    <div className="compose-editor-scroll"><div className={compare && !inlineDiff ? 'compose-editor-content compose-diff-content' : 'compose-editor-content'}>
      {compare && !inlineDiff && <div className="compose-diff-labels"><Text size="xs" fw={600}>{baseline}</Text><Text size="xs" fw={600}>Your draft</Text></div>}
      <div ref={host} className="compose-editor-surface" />
    </div></div>
    {!review && <Text size="xs" c="dimmed">{tabMovesFocus ? 'Tab moves focus' : 'Tab indents by 2 spaces'} · Shift+Tab unindents · Ctrl/Cmd+S opens Review & deploy · Ctrl+M (Mac: Ctrl+Shift+M) toggles Tab focus · F1 for commands</Text>}
  </Stack>
}
