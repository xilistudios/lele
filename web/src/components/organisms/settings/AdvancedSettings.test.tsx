import '../../../test/setup'
import { afterEach, describe, expect, test } from 'bun:test'
import { cleanup, fireEvent, render, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { MemoryRouter } from 'react-router-dom'
import { SettingsProvider, useSettings } from '../../../contexts/SettingsContext'
import { ThemeProvider } from '../../../contexts/ThemeContext'
import { useSettingsConfig } from '../../../hooks/useSettingsConfig'
import type { EditableConfig } from '../../../lib/types'
import type { ApiClient } from '../../../services/http/client'
import { channelsBlock, webToolsBlock } from '../../../test/configDocument'
import i18n from '../../../test/i18n'
import { typeInto } from '../../../test/typeInto'
import { AdvancedSettings } from './AdvancedSettings'
import { GeneralSettings } from './GeneralSettings'

const tr = (key: string, options?: Record<string, unknown>) => i18n.t(key, options) as string

const shapeMessage = (path: string, kind: 'object' | 'array' | 'string' = 'object') =>
  tr(`settings.shapeError.${kind}`, { path })

const meta = {
  config_path: '/tmp/config.json',
  source: 'file',
  can_save: true,
  restart_required_sections: [],
  secrets_by_path: {},
}

const CONFIG = {
  agents: {
    defaults: {
      workspace: '~/.lele/workspace',
      restrict_to_workspace: false,
      provider: 'test',
      model: 'test/model',
      max_tokens: 4096,
      max_tool_iterations: 20,
      max_read_lines: 2000,
      memory_max_lines: 100,
    },
    list: [{ id: 'coder', workspace: '~/.lele/workspace-coder' }],
  },
  bindings: [{ agent_id: 'coder', match: { channel: 'telegram' } }],
  channels: channelsBlock(),
  providers: {},
  gateway: { host: '127.0.0.1', port: 18793 },
  tools: { web: webToolsBlock(), exec: {}, cron: {} },
  heartbeat: { enabled: false, interval: 30 },
  devices: { enabled: false, monitor_usb: false },
  logs: { enabled: false, max_days: 7, path: '', rotation: 'daily' },
} as unknown as EditableConfig

function makeApi(config: EditableConfig): ApiClient {
  return {
    config: async () => ({ config, meta }),
    models: async () => ({ models: [], model_groups: [] }),
    skills: async () => ({ skills: [] }),
    tools: async () => ({ tools: [] }),
  } as unknown as ApiClient
}

function DraftProbe() {
  const { draftConfig } = useSettings()
  return <div data-testid="draft-agents">{JSON.stringify(draftConfig?.agents ?? null)}</div>
}

function SettingsHarness({ api }: { api: ApiClient }) {
  const settingsState = useSettingsConfig(api)
  const [tab, setTab] = useState<'advanced' | 'general'>('advanced')

  if (!settingsState.draftConfig) return null
  return (
    <ThemeProvider>
      <SettingsProvider settingsState={settingsState} api={api}>
        <MemoryRouter>
          <DraftProbe />
          <button type="button" onClick={() => setTab('advanced')}>
            open-advanced
          </button>
          <button type="button" onClick={() => setTab('general')}>
            open-general
          </button>
          {tab === 'advanced' ? <AdvancedSettings /> : <GeneralSettings />}
        </MemoryRouter>
      </SettingsProvider>
    </ThemeProvider>
  )
}

async function openRawJsonEditor(container: HTMLElement) {
  const toggle = await waitFor(() => {
    const button = Array.from(container.querySelectorAll('button')).find(
      (candidate) => candidate.textContent === tr('settings.showRawJson'),
    )
    if (!button) throw new Error('raw json toggle not rendered')
    return button
  })
  fireEvent.click(toggle)
  const textarea = await waitFor(() => {
    const element = container.querySelector('textarea')
    if (!element) throw new Error('raw json textarea not rendered')
    return element as HTMLTextAreaElement
  })
  return textarea
}

const errorLabelShown = (container: HTMLElement, key: string) =>
  (container.textContent ?? '').includes(tr(key))

const shapeErrorShown = (container: HTMLElement) =>
  errorLabelShown(container, 'settings.jsonShapeError')

const syntaxErrorShown = (container: HTMLElement) =>
  errorLabelShown(container, 'settings.jsonValidationError')

const draftAgents = (container: HTMLElement) =>
  JSON.parse(container.querySelector('[data-testid="draft-agents"]')?.textContent ?? 'null')

async function renderAdvanced(config: EditableConfig = CONFIG) {
  const api = makeApi(config)
  const utils = render(<SettingsHarness api={api} />)
  const textarea = await openRawJsonEditor(utils.container)
  return { ...utils, textarea }
}

const bindingInput = () => document.getElementById('bindings.0.agent_id') as HTMLInputElement | null

afterEach(() => cleanup())

describe('AdvancedSettings — binding cards keep their identity while typing', () => {
  test('editing the binding agent id keeps the field focused', async () => {
    await renderAdvanced()

    const input = bindingInput() as HTMLInputElement
    input.focus()
    input.value = ''
    fireEvent.change(input, { target: { value: '' } })
    typeInto(bindingInput() as HTMLInputElement, 'planner')

    expect(bindingInput()?.value).toBe('planner')
    expect(document.activeElement).toBe(bindingInput())
  })
})

describe('AdvancedSettings — the raw JSON editor rejects configs the UI cannot render', () => {
  test('a config without agents.defaults shows an inline error and keeps the draft', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, { target: { value: '{"agents":{}}' } })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))
    expect(container.textContent).toContain(shapeMessage('agents.defaults'))
    expect(draftAgents(container)).toEqual(CONFIG.agents)
  })

  test('a non-object agents section shows an inline error and keeps the draft', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, { target: { value: '{"agents":"x"}' } })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))
    expect(container.textContent).toContain(shapeMessage('agents'))
    expect(draftAgents(container)).toEqual(CONFIG.agents)
  })

  test('invalid JSON keeps the draft untouched', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, { target: { value: '{"agents":' } })

    await waitFor(() => expect(syntaxErrorShown(container)).toBe(true))
    expect(shapeErrorShown(container)).toBe(false)
    expect(draftAgents(container)).toEqual(CONFIG.agents)
  })

  test('a well-formed config replaces the draft', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, {
      target: { value: JSON.stringify({ ...CONFIG, gateway: { host: '0.0.0.0', port: 9000 } }) },
    })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(false))
    expect(draftAgents(container)).toEqual(CONFIG.agents)
    const port = document.getElementById('gateway.port') as HTMLInputElement | null
    expect(port?.value).toBe('9000')
  })

  test('switching to the general tab after a rejected paste does not crash', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, { target: { value: '{"agents":{}}' } })
    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))

    const general = Array.from(container.querySelectorAll('button')).find(
      (candidate) => candidate.textContent === 'open-general',
    )
    fireEvent.click(general as HTMLButtonElement)

    const workspace = await waitFor(() => {
      const element = container.querySelector('#agents\\.defaults\\.workspace')
      if (!element) throw new Error('workspace input not rendered')
      return element as HTMLInputElement
    })
    expect(workspace.value).toBe('~/.lele/workspace')
    expect(draftAgents(container)).toEqual(CONFIG.agents)
  })
})

const PLAIN_CONFIG = {
  agents: { defaults: { workspace: '~/.lele/workspace' }, list: [{ id: 'coder' }] },
  channels: channelsBlock(),
  providers: {},
  gateway: { host: '127.0.0.1', port: 18793 },
  tools: { web: webToolsBlock(), exec: {}, cron: {} },
  heartbeat: { enabled: false, interval: 30 },
  devices: { enabled: false, monitor_usb: false },
  logs: { enabled: false, max_days: 7 },
} as unknown as EditableConfig

async function expectRejectedPaste(
  document: unknown,
  expectedPath: string,
  config: EditableConfig = CONFIG,
) {
  const { container, textarea } = await renderAdvanced(config)

  fireEvent.change(textarea, { target: { value: JSON.stringify(document) } })

  await waitFor(() => expect(shapeErrorShown(container)).toBe(true))
  expect(container.textContent).toContain(expectedPath)
  expect(draftAgents(container)).toEqual(config.agents)
}

describe('AdvancedSettings — every pasted shape the tabs cannot render is rejected', () => {
  test('a null binding', async () => {
    await expectRejectedPaste({ ...CONFIG, bindings: [null] }, shapeMessage('bindings[0]'))
  })

  test('a binding without match', async () => {
    await expectRejectedPaste(
      { ...CONFIG, bindings: [{ agent_id: 'coder' }] },
      shapeMessage('bindings[0].match'),
    )
  })

  test('a null agent', async () => {
    await expectRejectedPaste(
      { ...CONFIG, agents: { ...CONFIG.agents, list: [null] } },
      shapeMessage('agents.list[0]'),
    )
  })

  test('a bindings section that is not a list, on a config that had none', async () => {
    await expectRejectedPaste(
      { ...PLAIN_CONFIG, bindings: 'x' },
      shapeMessage('bindings', 'array'),
      PLAIN_CONFIG,
    )
  })

  test('a groups.list that is not a list', async () => {
    await expectRejectedPaste(
      { ...CONFIG, groups: { list: 'x' } },
      shapeMessage('groups.list', 'array'),
    )
  })

  test('a null provider entry', async () => {
    await expectRejectedPaste(
      { ...CONFIG, providers: { openai: null } },
      shapeMessage('providers.openai'),
    )
  })

  test('switching to the general tab after a rejected paste keeps every tab alive', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, {
      target: { value: JSON.stringify({ ...CONFIG, agents: { defaults: {}, list: [null] } }) },
    })
    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))

    const general = Array.from(container.querySelectorAll('button')).find(
      (candidate) => candidate.textContent === 'open-general',
    )
    fireEvent.click(general as HTMLButtonElement)

    const workspace = await waitFor(() => {
      const element = container.querySelector('#agents\\.defaults\\.workspace')
      if (!element) throw new Error('workspace input not rendered')
      return element as HTMLInputElement
    })
    expect(workspace.value).toBe('~/.lele/workspace')
  })
})
const errorBanner = (container: HTMLElement) =>
  within(container).queryByRole('alert') as HTMLElement | null

const errorMessages = (container: HTMLElement) => {
  const banner = errorBanner(container)
  if (!banner) return []
  return within(banner)
    .queryAllByRole('listitem')
    .map((item) => item.textContent ?? '')
}

describe('AdvancedSettings — the structure error is visible without scrolling', () => {
  test('the banner renders above the editor, not below the tall textarea', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, { target: { value: '{"agents":{}}' } })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))
    expect(errorBanner(container)).not.toBeNull()

    const banner = errorBanner(container)
    if (!banner) throw new Error('structure error banner not rendered')
    expect(banner.compareDocumentPosition(textarea)).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })
})

describe('AdvancedSettings — every shape error is reported, not only the first', () => {
  test('a document whose first section hides a second mistake reports both', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, { target: { value: '{"agents":{"list":[null]}}' } })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))
    const messages = errorMessages(container)
    expect(messages).toContain(shapeMessage('agents.defaults'))
    expect(messages).toContain(shapeMessage('agents.list[0]'))
  })

  test('the report stops at five errors', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, {
      target: {
        value: JSON.stringify({
          agents: {},
          bindings: 'x',
          channels: null,
          providers: null,
          gateway: null,
          tools: null,
          heartbeat: null,
          devices: null,
          logs: null,
        }),
      },
    })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))
    expect(errorMessages(container)).toHaveLength(5)
  })

  test('a JSON syntax error still shows its single message', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, { target: { value: '{"agents":' } })

    await waitFor(() => expect(syntaxErrorShown(container)).toBe(true))
    expect(errorMessages(container)).toHaveLength(1)
  })
})
describe('AdvancedSettings — partial sections the tabs index are rejected with their path', () => {
  test('a channels section without any channel block', async () => {
    await expectRejectedPaste({ ...CONFIG, channels: {} }, shapeMessage('channels.whatsapp'))
  })

  test('a channels section with only the blocks an older config had', async () => {
    await expectRejectedPaste(
      { ...CONFIG, channels: { telegram: { enabled: true } } },
      shapeMessage('channels.whatsapp'),
    )
  })

  test('a tools.web section without any web tool', async () => {
    await expectRejectedPaste(
      { ...CONFIG, tools: { ...CONFIG.tools, web: {} } },
      shapeMessage('tools.web.brave'),
    )
  })

  test('a tools.web section missing the later tools', async () => {
    await expectRejectedPaste(
      { ...CONFIG, tools: { ...CONFIG.tools, web: { brave: { enabled: false } } } },
      shapeMessage('tools.web.duckduckgo'),
    )
  })

  test('a null web-tool block', async () => {
    await expectRejectedPaste(
      { ...CONFIG, tools: { ...CONFIG.tools, web: { ...webToolsBlock(), brave: null } } },
      shapeMessage('tools.web.brave'),
    )
  })

  test('every required section present but empty', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, {
      target: {
        value: JSON.stringify({
          ...CONFIG,
          channels: {},
          tools: { ...CONFIG.tools, web: {} },
        }),
      },
    })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(true))
    expect(errorMessages(container)).toEqual([
      shapeMessage('channels.whatsapp'),
      shapeMessage('channels.telegram'),
      shapeMessage('channels.feishu'),
      shapeMessage('channels.discord'),
      shapeMessage('channels.maixcam'),
    ])
    expect(draftAgents(container)).toEqual(CONFIG.agents)
  })

  test('a wrong value is named even when the document omits many required blocks', async () => {
    await expectRejectedPaste(
      {
        ...PLAIN_CONFIG,
        channels: { telegram: { enabled: false } },
        providers: { openai: null },
      },
      shapeMessage('providers.openai'),
      PLAIN_CONFIG,
    )
  })

  test('a provider entry without api_key renders instead of being rejected', async () => {
    const { container, textarea } = await renderAdvanced()

    fireEvent.change(textarea, {
      target: {
        value: JSON.stringify({
          ...CONFIG,
          providers: { openai: { type: 'openai', api_base: 'https://api.openai.com/v1' } },
        }),
      },
    })

    await waitFor(() => expect(shapeErrorShown(container)).toBe(false))
    expect(container.textContent).not.toContain(tr('settings.jsonShapeError'))
  })
})
