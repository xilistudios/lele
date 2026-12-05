import '../../../test/setup'
import { afterEach, describe, expect, test } from 'bun:test'
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import '../../../test/i18n'
import { SettingsProvider } from '../../../contexts/SettingsContext'
import type { SafeClientInfo } from '../../../lib/types'
import type { ApiClient } from '../../../services/http/client'
import { makeState, tr } from '../../../test/agentsHarness'
import { NativeClientsSettings } from './NativeClientsSettings'

afterEach(() => {
  cleanup()
})

const TIMESTAMP = '2026-01-01T00:00:00Z'

const THIS_DEVICE: SafeClientInfo = {
  client_id: 'desktop-local',
  device_name: 'Lele Desktop',
  created: TIMESTAMP,
  expires: TIMESTAMP,
  last_seen: TIMESTAMP,
  is_current: true,
}

const OTHER_DEVICE: SafeClientInfo = {
  client_id: 'phone-1',
  device_name: 'My Phone',
  created: TIMESTAMP,
  expires: TIMESTAMP,
  last_seen: TIMESTAMP,
  is_current: false,
}

function setup(clients: SafeClientInfo[] = [THIS_DEVICE, OTHER_DEVICE]) {
  const removed: string[] = []
  const api = {
    listClients: async () => clients,
    removeClient: async (clientId: string) => {
      removed.push(clientId)
      return { status: 'ok' }
    },
  } as unknown as ApiClient

  const utils = render(
    <SettingsProvider settingsState={makeState([{ id: 'coder' }])} api={api}>
      <NativeClientsSettings />
    </SettingsProvider>,
  )

  const rows = () => Array.from(utils.container.querySelectorAll('tbody tr'))
  const rowOf = (deviceName: string) =>
    rows().find((row) => row.textContent?.includes(deviceName)) as HTMLTableRowElement
  const buttonsIn = (row: HTMLElement, label: string) =>
    Array.from(row.querySelectorAll('button')).filter((button) => button.textContent === label)

  const loaded = () => waitFor(() => expect(rows()).toHaveLength(clients.length))

  return { ...utils, removed, rows, rowOf, buttonsIn, loaded }
}

const revokeLabel = () => tr('settings.native.revoke')

describe('NativeClientsSettings — the calling device is not revocable', () => {
  test('the current device shows a marker instead of a revoke button', async () => {
    const utils = setup()
    await utils.loaded()

    const currentRow = utils.rowOf(THIS_DEVICE.device_name as string)
    expect(utils.buttonsIn(currentRow, revokeLabel())).toHaveLength(0)
    expect(currentRow.textContent).toContain(tr('settings.native.thisDevice'))
  })

  test('other devices keep the revoke button and its confirm dialog', async () => {
    const utils = setup()
    await utils.loaded()

    const otherRow = utils.rowOf(OTHER_DEVICE.device_name as string)
    const [revoke] = utils.buttonsIn(otherRow, revokeLabel())
    expect(revoke).toBeDefined()

    fireEvent.click(revoke as HTMLButtonElement)
    await waitFor(() =>
      expect(utils.container.textContent).toContain(tr('settings.native.confirmRevokeTitle')),
    )

    const dialog = utils.container.querySelector('dialog[open]') as HTMLDialogElement
    fireEvent.click(utils.buttonsIn(dialog, revokeLabel())[0] as HTMLButtonElement)

    await waitFor(() => expect(utils.removed).toEqual([OTHER_DEVICE.client_id]))
  })
})
