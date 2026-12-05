import { useCallback, useEffect, useRef, useState } from 'react'
import { useSettings } from '../../../contexts/SettingsContext'
import { getErrorForPath, isDirtyPath } from '../../../hooks/useSettingsHelpers'
import { useStableListKeys } from '../../../hooks/useStableListKeys'
import { type ConfigShapeError, findConfigShapeErrors } from '../../../lib/configShape'
import type { EditableConfig } from '../../../lib/types'
import { AddButton } from '../../atoms/AddButton'
import { RemoveButton } from '../../atoms/RemoveButton'
import { NumberInput, SettingsField, SettingsSection, TextInput } from '../../molecules'

const CARD_CLS = 'rounded border border-border bg-background-primary p-4'

const MAX_SHAPE_ERRORS = 5

type JsonError = { kind: 'syntax' | 'shape'; messages: string[] }

export function AdvancedSettings() {
  const {
    draftConfig,
    dirtyPaths,
    validationErrors,
    updateField,
    replaceDraft,
    isRestartRequired,
    t,
  } = useSettings()
  const [showRawJson, setShowRawJson] = useState(false)
  const [rawJsonText, setRawJsonText] = useState('')
  const [jsonError, setJsonError] = useState<JsonError | null>(null)
  const [copied, setCopied] = useState(false)
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const isInternalChange = useRef(false)
  const copiedTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  useEffect(() => {
    return () => {
      if (copiedTimeoutRef.current) clearTimeout(copiedTimeoutRef.current)
    }
  }, [])

  useEffect(() => {
    if (showRawJson && draftConfig && !isInternalChange.current) {
      setRawJsonText(JSON.stringify(draftConfig, null, 2))
      setJsonError(null)
    }
    isInternalChange.current = false
  }, [showRawJson, draftConfig])

  const describeShapeError = useCallback(
    (error: ConfigShapeError): string =>
      error.path
        ? t(`settings.shapeError.${error.kind}`, { path: error.path })
        : t('settings.shapeError.root'),
    [t],
  )

  const parseRawJson = useCallback(
    (value: string): EditableConfig | null => {
      let parsed: unknown
      try {
        parsed = JSON.parse(value)
      } catch (err) {
        setJsonError({
          kind: 'syntax',
          messages: [err instanceof SyntaxError ? err.message : t('settings.jsonValidationError')],
        })
        return null
      }

      const shapeErrors = findConfigShapeErrors(parsed)
      if (shapeErrors.length > 0) {
        setJsonError({
          kind: 'shape',
          messages: shapeErrors.slice(0, MAX_SHAPE_ERRORS).map(describeShapeError),
        })
        return null
      }

      setJsonError(null)
      return parsed as EditableConfig
    },
    [describeShapeError, t],
  )

  const handleJsonChange = useCallback(
    (value: string) => {
      isInternalChange.current = true
      setRawJsonText(value)
      const parsed = parseRawJson(value)
      if (parsed) replaceDraft(parsed)
    },
    [parseRawJson, replaceDraft],
  )

  const handleFormatJson = useCallback(() => {
    const parsed = parseRawJson(rawJsonText)
    if (!parsed) return
    isInternalChange.current = true
    setRawJsonText(JSON.stringify(parsed, null, 2))
    replaceDraft(parsed)
  }, [parseRawJson, rawJsonText, replaceDraft])

  const handleCopyJson = useCallback(async () => {
    try {
      await navigator.clipboard.writeText(rawJsonText)
      setCopied(true)
      if (copiedTimeoutRef.current) clearTimeout(copiedTimeoutRef.current)
      copiedTimeoutRef.current = setTimeout(() => setCopied(false), 2000)
    } catch {}
  }, [rawJsonText])

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
      if (e.key === 'Tab') {
        e.preventDefault()
        const textarea = textareaRef.current
        if (!textarea) return
        const start = textarea.selectionStart
        const end = textarea.selectionEnd
        const newValue = `${rawJsonText.substring(0, start)}  ${rawJsonText.substring(end)}`
        isInternalChange.current = true
        setRawJsonText(newValue)
        requestAnimationFrame(() => {
          textarea.selectionStart = textarea.selectionEnd = start + 2
        })
        const parsed = parseRawJson(newValue)
        if (parsed) replaceDraft(parsed)
      }
    },
    [parseRawJson, rawJsonText, replaceDraft],
  )

  const bindingKeys = useStableListKeys(draftConfig?.bindings?.length ?? 0, 'binding')

  if (!draftConfig) return null
  const bindings = draftConfig.bindings || []

  const addBinding = () => {
    updateField('bindings', [...bindings, { agent_id: '', match: { channel: '' } }])
  }

  const removeBinding = (index: number) => {
    updateField(
      'bindings',
      bindings.filter((_b: unknown, i: number) => i !== index),
    )
  }

  return (
    <div className="space-y-6">
      <SettingsSection
        title={t('settings.sections.gateway')}
        isRestartRequired={isRestartRequired('gateway')}
      >
        <SettingsField
          label={t('settings.fields.gatewayHost')}
          path="gateway.host"
          isDirty={isDirtyPath(dirtyPaths, 'gateway.host')}
          error={getErrorForPath(validationErrors, 'gateway.host')}
        >
          <TextInput
            id="gateway.host"
            value={draftConfig.gateway.host}
            onChange={(v) => updateField('gateway.host', v)}
          />
        </SettingsField>
        <SettingsField
          label={t('settings.fields.gatewayPort')}
          path="gateway.port"
          isDirty={isDirtyPath(dirtyPaths, 'gateway.port')}
          error={getErrorForPath(validationErrors, 'gateway.port')}
        >
          <NumberInput
            id="gateway.port"
            value={draftConfig.gateway.port}
            onChange={(v) => updateField('gateway.port', v)}
            min={1}
            max={65535}
          />
        </SettingsField>
      </SettingsSection>

      <SettingsSection title={t('settings.sections.bindings')}>
        <div className="mb-4">
          <AddButton onClick={addBinding}>{t('settings.addBinding')}</AddButton>
        </div>

        {bindings.length === 0 && (
          <p className="text-xs text-text-tertiary">{t('settings.noBindings')}</p>
        )}

        {bindings.map(
          (
            binding: {
              agent_id: string
              match: {
                channel: string
                account_id?: string
                guild_id?: string
                team_id?: string
                peer?: { kind: string; id: string }
              }
            },
            index: number,
          ) => (
            <div key={bindingKeys[index]} className={CARD_CLS}>
              <div className="mb-3 flex items-center justify-between">
                <span className="text-xs font-medium text-text-secondary">
                  {t('settings.sections.bindings')} #{index + 1}
                </span>
                <RemoveButton
                  onClick={() => removeBinding(index)}
                  ariaLabel={t('settings.removeBinding')}
                />
              </div>
              <div className="space-y-3">
                <SettingsField
                  label={t('settings.fields.bindingAgentId')}
                  path={`bindings.${index}.agent_id`}
                  isDirty={isDirtyPath(dirtyPaths, `bindings.${index}.agent_id`)}
                >
                  <TextInput
                    id={`bindings.${index}.agent_id`}
                    value={binding.agent_id}
                    onChange={(v) => updateField(`bindings.${index}.agent_id`, v)}
                  />
                </SettingsField>
                <SettingsField
                  label={t('settings.fields.bindingChannel')}
                  path={`bindings.${index}.match.channel`}
                  isDirty={isDirtyPath(dirtyPaths, `bindings.${index}.match.channel`)}
                >
                  <TextInput
                    id={`bindings.${index}.match.channel`}
                    value={binding.match?.channel ?? ''}
                    onChange={(v) => updateField(`bindings.${index}.match.channel`, v)}
                  />
                </SettingsField>
                <SettingsField
                  label={t('settings.fields.bindingAccountId')}
                  path={`bindings.${index}.match.account_id`}
                  isDirty={isDirtyPath(dirtyPaths, `bindings.${index}.match.account_id`)}
                >
                  <TextInput
                    id={`bindings.${index}.match.account_id`}
                    value={binding.match.account_id || ''}
                    onChange={(v) =>
                      updateField(`bindings.${index}.match.account_id`, v || undefined)
                    }
                  />
                </SettingsField>
                <SettingsField
                  label={t('settings.fields.bindingGuildId')}
                  path={`bindings.${index}.match.guild_id`}
                  isDirty={isDirtyPath(dirtyPaths, `bindings.${index}.match.guild_id`)}
                >
                  <TextInput
                    id={`bindings.${index}.match.guild_id`}
                    value={binding.match.guild_id || ''}
                    onChange={(v) =>
                      updateField(`bindings.${index}.match.guild_id`, v || undefined)
                    }
                  />
                </SettingsField>
                <SettingsField
                  label={t('settings.fields.bindingTeamId')}
                  path={`bindings.${index}.match.team_id`}
                  isDirty={isDirtyPath(dirtyPaths, `bindings.${index}.match.team_id`)}
                >
                  <TextInput
                    id={`bindings.${index}.match.team_id`}
                    value={binding.match.team_id || ''}
                    onChange={(v) => updateField(`bindings.${index}.match.team_id`, v || undefined)}
                  />
                </SettingsField>
                {binding.match.peer && (
                  <>
                    <SettingsField
                      label={t('settings.fields.bindingPeerKind')}
                      path={`bindings.${index}.match.peer.kind`}
                      isDirty={isDirtyPath(dirtyPaths, `bindings.${index}.match.peer.kind`)}
                    >
                      <TextInput
                        id={`bindings.${index}.match.peer.kind`}
                        value={binding.match.peer.kind}
                        onChange={(v) => updateField(`bindings.${index}.match.peer.kind`, v)}
                      />
                    </SettingsField>
                    <SettingsField
                      label={t('settings.fields.bindingPeerId')}
                      path={`bindings.${index}.match.peer.id`}
                      isDirty={isDirtyPath(dirtyPaths, `bindings.${index}.match.peer.id`)}
                    >
                      <TextInput
                        id={`bindings.${index}.match.peer.id`}
                        value={binding.match.peer.id}
                        onChange={(v) => updateField(`bindings.${index}.match.peer.id`, v)}
                      />
                    </SettingsField>
                  </>
                )}
              </div>
            </div>
          ),
        )}
      </SettingsSection>

      <SettingsSection title={t('settings.sections.rawJson')}>
        <p className="mb-3 text-xs text-text-tertiary">{t('settings.rawJsonDescription')}</p>
        <div className="mb-3 flex flex-wrap gap-2">
          <button
            type="button"
            onClick={() => {
              setShowRawJson(!showRawJson)
              if (showRawJson) {
                setJsonError(null)
              }
            }}
            className="rounded border border-border px-3 py-2 text-xs text-text-secondary transition-colors hover:bg-surface-hover"
          >
            {showRawJson ? t('settings.hideRawJson') : t('settings.showRawJson')}
          </button>
          {showRawJson && (
            <>
              <button
                type="button"
                onClick={handleFormatJson}
                disabled={!!jsonError}
                title={t('settings.formatJson')}
                className="rounded border border-border px-3 py-2 text-xs text-text-secondary transition-colors hover:bg-surface-hover disabled:cursor-not-allowed disabled:opacity-40"
              >
                {t('settings.formatJson')}
              </button>
              <button
                type="button"
                onClick={handleCopyJson}
                className="rounded border border-border px-3 py-2 text-xs text-text-secondary transition-colors hover:bg-surface-hover"
              >
                {copied ? t('common.copied') : t('settings.copyJson')}
              </button>
              <span className="ml-auto self-center pr-1 text-xs text-text-tertiary">
                {t('settings.jsonLinesCount', { count: rawJsonText.split('\n').length })}
              </span>
            </>
          )}
        </div>
        {showRawJson && (
          <div className="relative">
            {jsonError && (
              <div
                data-testid="json-error"
                className="mb-2 rounded border border-state-error bg-state-error/10 p-3"
              >
                <div className="flex items-start gap-2">
                  <span className="mt-0.5 shrink-0 text-sm">⚠️</span>
                  <div>
                    <p className="text-xs font-medium text-state-error">
                      {t(
                        jsonError.kind === 'shape'
                          ? 'settings.jsonShapeError'
                          : 'settings.jsonValidationError',
                      )}
                    </p>
                    <ul className="mt-1 space-y-1 font-mono text-xs text-text-secondary whitespace-pre-wrap">
                      {jsonError.messages.map((message) => (
                        <li key={message}>{message}</li>
                      ))}
                    </ul>
                    <p className="mt-2 text-xs text-text-tertiary">
                      {t(
                        jsonError.kind === 'shape'
                          ? 'settings.jsonShapeErrorHint'
                          : 'settings.jsonErrorHint',
                      )}
                    </p>
                  </div>
                </div>
              </div>
            )}
            <textarea
              ref={textareaRef}
              value={rawJsonText}
              onChange={(e) => handleJsonChange(e.target.value)}
              onKeyDown={handleKeyDown}
              className={`h-[50vh] md:h-[500px] w-full rounded border p-3 font-mono text-xs focus:outline-none focus:ring-2 focus:ring-offset-2 focus:ring-offset-background-primary ${
                jsonError
                  ? 'border-state-error bg-state-error/10 text-text-primary focus:border-state-error focus:ring-state-error'
                  : 'border-border bg-background-primary text-text-primary focus:border-focus focus:ring-focus'
              }`}
              spellCheck={false}
              placeholder={t('settings.jsonEditorPlaceholder')}
            />
          </div>
        )}
      </SettingsSection>
    </div>
  )
}
