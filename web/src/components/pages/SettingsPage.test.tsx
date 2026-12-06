import '../../test/setup'
import { beforeEach, describe, expect, test } from 'bun:test'
import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import {
  Navigate,
  Outlet,
  RouterProvider,
  createMemoryRouter,
  useLocation,
  useNavigate,
  useParams,
} from 'react-router-dom'
import '../../test/i18n'
import { AppLogicContext, type AppLogicContextValue } from '../../contexts/AppLogicContext'
import { AuthContext, type AuthContextValue } from '../../contexts/AuthContext'
import { useSettings } from '../../contexts/SettingsContext'
import type { ApiClient } from '../../services/http/client'
import i18n from '../../test/i18n'
import { SettingsPage } from './SettingsPage'

function TabProbe() {
  const settings = useSettings()
  return (
    <div data-testid="probe-tab">
      {JSON.stringify({ hasDraft: !!settings.draftConfig, isDirty: settings.isDirty })}
      <button
        type="button"
        data-testid="probe-dirty"
        onClick={() => settings.updateField('agents.list.0.name', 'Changed')}
      >
        dirty
      </button>
    </div>
  )
}

function DetailProbe() {
  const settings = useSettings()
  return (
    <div data-testid="probe-detail">
      {JSON.stringify({ hasDraft: !!settings.draftConfig, isDirty: settings.isDirty })}
    </div>
  )
}

function AgentFilesProbe() {
  const { agentId, fileName } = useParams()
  return <div data-testid="probe-agent-files">{`${agentId}/${fileName ?? ''}`}</div>
}

let navigateRef: ((to: string) => void) | null = null
function NavigateCapture() {
  navigateRef = useNavigate()
  return null
}

function LocationProbe() {
  const location = useLocation()
  return <div data-testid="location">{location.pathname}</div>
}

function makeApi(counters: { config: number }): ApiClient {
  return {
    config: async () => {
      counters.config++
      return {
        config: { agents: { list: [{ id: 'coder', name: 'Coder' }] } },
        meta: {
          config_path: '/tmp/config.json',
          source: 'file',
          can_save: true,
          restart_required_sections: [],
          secrets_by_path: {},
        },
      }
    },
    models: async () => ({ models: [], model_groups: [] }),
    validateConfig: async () => ({ valid: true }),
    saveConfig: async () => ({ config: {}, meta: {} }),
  } as unknown as ApiClient
}

const logicValue = {
  sessions: [],
  currentSessionKey: null,
  parentSessionKey: null,
  processingSessions: new Set<string>(),
  chatMode: 'agent',
  groupsEnabled: false,
  sidebarOpen: true,
  mobileSidebarOpen: false,
  onCreateSession: () => undefined,
  onDeleteSession: () => undefined,
  onToggleSidebar: () => undefined,
  onSelectMode: () => undefined,
  onSelectSession: () => undefined,
  onLogout: async () => undefined,
  onCloseMobileSidebar: () => undefined,
  onOpenMobileSidebar: () => undefined,
} as unknown as AppLogicContextValue

function renderLayout(initialEntry: string, counters: { config: number }) {
  const authValue = {
    api: makeApi(counters),
    apiUrl: 'http://localhost',
    session: { token: 't', client_id: 'c', device_name: 'd', expires: '' },
  } as unknown as AuthContextValue

  return render(
    <AuthContext.Provider value={authValue}>
      <AppLogicContext.Provider value={logicValue}>
        <RouterProvider
          router={createMemoryRouter(
            [
              {
                element: (
                  <>
                    <NavigateCapture />
                    <LocationProbe />
                    <Outlet />
                  </>
                ),
                children: [
                  {
                    path: '/settings',
                    element: <SettingsPage />,
                    children: [
                      { index: true, element: <Navigate to="general" replace /> },
                      { path: ':tab', element: <TabProbe /> },
                      { path: 'agents/:agentId/:tab?', element: <DetailProbe /> },
                    ],
                  },
                  { path: '/settings/agent/:agentId/:fileName?', element: <AgentFilesProbe /> },
                  { path: '/chat', element: <div data-testid="chat-probe" /> },
                ],
              },
            ],
            { initialEntries: [initialEntry] },
          )}
        />
      </AppLogicContext.Provider>
    </AuthContext.Provider>,
  )
}

beforeEach(() => {
  cleanup()
  navigateRef = null
})

const tabStrip = (container: HTMLElement) =>
  container.querySelector('[data-testid="settings-tabs"]')

describe('SettingsPage — layout & tab strip', () => {
  test('renders the tab strip and the tab content for a settings tab', async () => {
    const view = renderLayout('/settings/providers', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())

    expect(tabStrip(view.container)).not.toBeNull()
    expect(
      view.container
        .querySelector('[data-testid="settings-tab-providers"]')
        ?.getAttribute('aria-current'),
    ).toBe('page')
  })

  test('every tab entry carries its own icon', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())

    const buttons = Array.from(tabStrip(view.container)?.querySelectorAll('button') ?? [])
    expect(buttons.length).toBeGreaterThan(0)

    const glyphs = buttons.map((button) => button.querySelector('svg')?.innerHTML ?? null)
    expect(glyphs).not.toContain(null)
    expect(new Set(glyphs).size).toBe(buttons.length)
  })

  test('the agents list is a settings tab: strip visible, Agents highlighted', async () => {
    const view = renderLayout('/settings/agents', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())

    expect(tabStrip(view.container)).not.toBeNull()
    expect(
      view.container
        .querySelector('[data-testid="settings-tab-agents"]')
        ?.getAttribute('aria-current'),
    ).toBe('page')
  })

  test('an agent detail page hides the settings strip and titles the header "Agentes"', async () => {
    const view = renderLayout('/settings/agents/coder/tools', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-detail')).not.toBeNull())

    expect(tabStrip(view.container)).toBeNull()
    expect(view.container.querySelector('h1')?.textContent).toBe('Agentes')
  })

  test('an unknown tab redirects to general', async () => {
    const view = renderLayout('/settings/nope', { config: 0 })
    await waitForState(() =>
      expect(view.getByTestId('location').textContent).toBe('/settings/general'),
    )
  })
})

describe('SettingsPage — one draft for the whole subtree', () => {
  test('useSettingsConfig is loaded once and survives tab ↔ agent navigation', async () => {
    const counters = { config: 0 }
    const view = renderLayout('/settings/general', counters)
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())
    await waitForState(() => expect(counters.config).toBe(1))

    act(() => {
      if (!navigateRef) throw new Error('navigate not captured')
      navigateRef('/settings/agents/coder/tools')
    })
    await waitForState(() => expect(view.getByTestId('probe-detail')).not.toBeNull())
    expect(counters.config).toBe(1)
    expect(view.getByTestId('probe-detail').textContent).toContain('"hasDraft":true')

    act(() => {
      if (!navigateRef) throw new Error('navigate not captured')
      navigateRef('/settings/providers')
    })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())
    expect(counters.config).toBe(1)
    expect(view.getByTestId('probe-tab').textContent).toContain('"hasDraft":true')
  })
})

describe('SettingsPage — new tabs', () => {
  const tabIds = (container: HTMLElement) =>
    Array.from(tabStrip(container)?.querySelectorAll('button') ?? []).map((button) =>
      button.getAttribute('data-testid'),
    )

  test('subagents is a settings tab: strip visible, highlighted, no redirect', async () => {
    const view = renderLayout('/settings/subagents', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())

    expect(view.getByTestId('location').textContent).toBe('/settings/subagents')
    expect(tabStrip(view.container)).not.toBeNull()
    expect(
      view.container
        .querySelector('[data-testid="settings-tab-subagents"]')
        ?.getAttribute('aria-current'),
    ).toBe('page')
  })

  test('mcp is a settings tab: strip visible, highlighted, no redirect', async () => {
    const view = renderLayout('/settings/mcp', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())

    expect(view.getByTestId('location').textContent).toBe('/settings/mcp')
    expect(tabStrip(view.container)).not.toBeNull()
    expect(
      view.container
        .querySelector('[data-testid="settings-tab-mcp"]')
        ?.getAttribute('aria-current'),
    ).toBe('page')
  })

  test('the strip places subagents after agents and mcp after tools', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())

    const ids = tabIds(view.container)
    expect(ids[ids.indexOf('settings-tab-agents') + 1]).toBe('settings-tab-subagents')
    expect(ids[ids.indexOf('settings-tab-tools') + 1]).toBe('settings-tab-mcp')
  })
})
describe('SettingsPage — scroll area containment', () => {
  test('the scroll area is a positioned containing block (structural pin)', async () => {
    const view = renderLayout('/settings/mcp', { config: 0 })
    await waitForState(() => expect(view.getByTestId('probe-tab')).not.toBeNull())

    const scrollArea = view.getByTestId('settings-scroll-area')
    expect(scrollArea.className).toContain('overflow-y-auto')
    expect(scrollArea.className).toContain('relative')
    expect(scrollArea.contains(view.getByTestId('probe-tab'))).toBe(true)
  })
})
const WAIT_BUDGET_MS = 10_000

async function waitForState(assertion: () => void) {
  await waitFor(assertion, { timeout: WAIT_BUDGET_MS, interval: 25 })
}

async function flushEffects() {
  await act(async () => {})
}

async function makeDirty(view: ReturnType<typeof renderLayout>) {
  await waitForState(() =>
    expect(view.getByTestId('probe-tab').textContent).toContain('"hasDraft":true'),
  )
  fireEvent.click(view.getByTestId('probe-dirty'))
  await waitForState(() =>
    expect(view.getByTestId('probe-tab').textContent).toContain('"isDirty":true'),
  )
  await flushEffects()
}

function navigateTo(path: string) {
  act(() => {
    if (!navigateRef) throw new Error('navigate not captured')
    navigateRef(path)
  })
}

describe('SettingsPage — unsaved draft leaving guard', () => {
  test('a dirty draft asks before leaving the settings subtree', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await makeDirty(view)

    navigateTo('/chat')

    await waitForState(() => expect(view.getByTestId('settings-leave-stay')).not.toBeNull())
    expect(view.getByTestId('location').textContent).toBe('/settings/general')

    fireEvent.click(view.getByTestId('settings-leave-stay'))
    await waitForState(() => expect(view.queryByTestId('settings-leave-stay')).toBeNull())
    expect(view.getByTestId('location').textContent).toBe('/settings/general')

    navigateTo('/chat')
    await waitForState(() => expect(view.getByTestId('settings-leave-discard')).not.toBeNull())
    fireEvent.click(view.getByTestId('settings-leave-discard'))

    await waitForState(() => expect(view.getByTestId('location').textContent).toBe('/chat'))
  }, 30_000)

  test('a clean draft never blocks navigation', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await waitForState(() =>
      expect(view.getByTestId('probe-tab').textContent).toContain('"hasDraft":true'),
    )

    navigateTo('/chat')

    await waitForState(() => expect(view.getByTestId('location').textContent).toBe('/chat'))
    expect(view.queryByTestId('settings-leave-stay')).toBeNull()
  }, 30_000)

  test('switching settings tabs is not blocked while the draft is dirty', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await makeDirty(view)

    fireEvent.click(view.container.querySelector('[data-testid="settings-tab-mcp"]') as HTMLElement)

    await waitForState(() => expect(view.getByTestId('location').textContent).toBe('/settings/mcp'))
    expect(view.queryByTestId('settings-leave-stay')).toBeNull()
    expect(view.getByTestId('probe-tab').textContent).toContain('"isDirty":true')
  }, 30_000)

  test('saving the draft clears the guard', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await makeDirty(view)

    fireEvent.click(view.getByRole('button', { name: i18n.t('common.save') }))

    await waitForState(() =>
      expect(view.getByTestId('probe-tab').textContent).toContain('"isDirty":false'),
    )
    await flushEffects()

    navigateTo('/chat')

    await waitForState(() => expect(view.getByTestId('location').textContent).toBe('/chat'))
    expect(view.queryByTestId('settings-leave-stay')).toBeNull()
  }, 30_000)

  test('an agent config page is not blocked while dirty: it is a child of the settings draft', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await makeDirty(view)

    navigateTo('/settings/agents/coder/tools')

    await waitForState(() => expect(view.getByTestId('probe-detail')).not.toBeNull())
    expect(view.getByTestId('location').textContent).toBe('/settings/agents/coder/tools')
    expect(view.getByTestId('probe-detail').textContent).toContain('"isDirty":true')
    expect(view.queryByTestId('settings-leave-stay')).toBeNull()
  }, 30_000)

  test('the agent files page IS blocked while dirty: it is a sibling route that unmounts the draft', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await makeDirty(view)

    navigateTo('/settings/agent/coder/AGENTS.md')

    await waitForState(() => expect(view.getByTestId('settings-leave-stay')).not.toBeNull())
    expect(view.getByTestId('location').textContent).toBe('/settings/general')
    expect(view.queryByTestId('probe-agent-files')).toBeNull()

    fireEvent.click(view.getByTestId('settings-leave-discard'))

    await waitForState(() =>
      expect(view.getByTestId('location').textContent).toBe('/settings/agent/coder/AGENTS.md'),
    )
    expect(view.getByTestId('probe-agent-files').textContent).toBe('coder/AGENTS.md')
  }, 30_000)

  test('a dirty draft blocks the browser from closing the tab', async () => {
    const view = renderLayout('/settings/general', { config: 0 })
    await makeDirty(view)

    const dirtyUnload = new window.Event('beforeunload', { cancelable: true })
    window.dispatchEvent(dirtyUnload)
    expect(dirtyUnload.defaultPrevented).toBe(true)

    fireEvent.click(view.getByRole('button', { name: i18n.t('common.save') }))
    await waitForState(() =>
      expect(view.getByTestId('probe-tab').textContent).toContain('"isDirty":false'),
    )
    await flushEffects()

    const cleanUnload = new window.Event('beforeunload', { cancelable: true })
    window.dispatchEvent(cleanUnload)
    expect(cleanUnload.defaultPrevented).toBe(false)
  }, 30_000)
})
const modalBackdrop = (container: HTMLElement) =>
  container.querySelector('div[aria-hidden="true"].absolute.inset-0') as HTMLElement | null

async function expectStaysAfter(
  view: ReturnType<typeof renderLayout>,
  dismiss: (container: HTMLElement) => void,
) {
  await makeDirty(view)

  navigateTo('/chat')
  await waitForState(() => expect(view.getByTestId('settings-leave-stay')).not.toBeNull())

  act(() => dismiss(view.container))

  await waitForState(() => expect(view.queryByTestId('settings-leave-stay')).toBeNull())
  expect(view.getByTestId('location').textContent).toBe('/settings/general')
  expect(view.getByTestId('probe-tab').textContent).toContain('"isDirty":true')
}

describe('SettingsPage — dismissing the leave modal keeps the draft', () => {
  test('Escape keeps the draft and stays on the page', async () => {
    const view = renderLayout('/settings/general', { config: 0 })

    await expectStaysAfter(view, () => {
      fireEvent.keyDown(document, { key: 'Escape' })
    })
  }, 30_000)

  test('a click on the backdrop keeps the draft and stays on the page', async () => {
    const view = renderLayout('/settings/general', { config: 0 })

    await expectStaysAfter(view, (container) => {
      const backdrop = modalBackdrop(container)
      if (!backdrop) throw new Error('modal backdrop not rendered')
      fireEvent.click(backdrop)
    })
  }, 30_000)

  test('the close button keeps the draft and stays on the page', async () => {
    const view = renderLayout('/settings/general', { config: 0 })

    await expectStaysAfter(view, (container) => {
      const closeButton = container.querySelector('dialog button[aria-label]')
      if (!closeButton) throw new Error('modal close button not rendered')
      fireEvent.click(closeButton)
    })
  }, 30_000)
})
