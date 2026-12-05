import '../../../test/setup'
import { afterEach, describe, expect, test } from 'bun:test'
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { SettingsProvider } from '../../../contexts/SettingsContext'
import { useSettingsConfig } from '../../../hooks/useSettingsConfig'
import i18n from '../../../i18n'
import type { EditableConfig } from '../../../lib/types'
import type { ApiClient } from '../../../services/http/client'
import { typeInto } from '../../../test/typeInto'
import { GroupsSettings } from './GroupsSettings'

const tr = (key: string, options?: Record<string, unknown>) => i18n.t(key, options) as string

const meta = {
  config_path: '/tmp/config.json',
  source: 'file',
  can_save: true,
  restart_required_sections: [],
  secrets_by_path: {},
}

function makeConfig(groups: unknown[]): EditableConfig {
  return {
    agents: { defaults: {}, list: [{ id: 'coder' }] },
    channels: {},
    providers: {},
    gateway: {},
    tools: {},
    heartbeat: {},
    devices: {},
    logs: {},
    groups: { list: groups },
  } as unknown as EditableConfig
}

function makeApi(config: EditableConfig): ApiClient {
  return {
    config: async () => ({ config, meta }),
    models: async () => ({ models: [], model_groups: [] }),
    skills: async () => ({ skills: [] }),
    tools: async () => ({ tools: [] }),
  } as unknown as ApiClient
}

function GroupsHarness({ api }: { api: ApiClient }) {
  const settingsState = useSettingsConfig(api)
  if (!settingsState.draftConfig) return null
  return (
    <SettingsProvider settingsState={settingsState} api={api}>
      <MemoryRouter>
        <GroupsSettings />
      </MemoryRouter>
    </SettingsProvider>
  )
}

const idInput = () => document.getElementById('groups.list.0.id') as HTMLInputElement | null

async function renderGroups(groups: unknown[]) {
  const api = makeApi(makeConfig(groups))
  const utils = render(<GroupsHarness api={api} />)
  await waitFor(() => expect(idInput()).not.toBeNull())
  const card = idInput()?.closest('div.rounded-lg') as HTMLElement
  const expand = Array.from(card.querySelectorAll('button')).find(
    (button) => button.getAttribute('aria-label') === tr('common.expand'),
  )
  if (expand) fireEvent.click(expand)
  return utils
}

afterEach(() => cleanup())

describe('GroupsSettings — the profile ID field keeps focus while typing', () => {
  test('a new profile accepts a multi-character id without losing focus', async () => {
    await renderGroups([{ id: '', participants: [], strategy: 'round_robin' }])

    const input = idInput() as HTMLInputElement
    const typed = typeInto(input, 'team')

    expect(typed).toBe('team')
    expect(idInput()?.value).toBe('team')
    expect(document.activeElement).toBe(idInput())
  })

  test('a profile without a participants array still renders', async () => {
    await renderGroups([{ id: 'team', strategy: 'round_robin' }])

    expect(idInput()?.value).toBe('team')
  })

  test('editing the id of an existing profile keeps the field focused', async () => {
    await renderGroups([{ id: 'team', participants: [], strategy: 'round_robin' }])

    const input = idInput() as HTMLInputElement
    typeInto(input, 'squad')

    expect(idInput()?.value).toBe('squad')
    expect(document.activeElement).toBe(idInput())
  })
})
