import '../../test/setup'
import { afterEach, beforeEach, describe, expect, test } from 'bun:test'
import { act, cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import { Link, RouterProvider, createMemoryRouter, useLocation } from 'react-router-dom'
import '../../test/i18n'
import { AppLogicContext, type AppLogicContextValue } from '../../contexts/AppLogicContext'
import { AuthContext, type AuthContextValue } from '../../contexts/AuthContext'
import i18n from '../../i18n'
import { stubApi } from '../../test/appLogicHarness'
import { AgentFilesRoute } from './AgentFilesPage'

const tr = (key: string, options?: Record<string, unknown>) => i18n.t(key, options) as string

const CONTENTS: Record<string, string> = {
  'AGENTS.md': 'agents instructions',
  'SOUL.md': 'soul instructions',
}

type SaveCall = { agentId: string; fileName: string; content: string }

function makeApi(overrides: Record<string, unknown> = {}) {
  return stubApi({
    agentFiles: async () => ({
      files: [{ name: 'AGENTS.md' }, { name: 'SOUL.md' }],
    }),
    agentFile: async (_agentId: string, fileName: string) => ({
      content: CONTENTS[fileName] ?? '',
    }),
    agentFileSave: async (agentId: string, fileName: string, content: string) => {
      saves.push({ agentId, fileName, content })
      return {}
    },
    ...overrides,
  })
}

let saves: SaveCall[] = []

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

function LocationProbe() {
  const location = useLocation()
  return <div data-testid="location">{location.pathname}</div>
}

function renderPage(
  entry = '/settings/agent/coder/AGENTS.md',
  overrides: Record<string, unknown> = {},
) {
  const api = makeApi(overrides)
  const authValue = {
    api,
    apiUrl: 'http://localhost',
    session: { token: 't', client_id: 'c', device_name: 'd', expires: '' },
  } as unknown as AuthContextValue

  const router = createMemoryRouter(
    [
      {
        path: '/settings/agent/:agentId/:fileName?',
        element: (
          <>
            <LocationProbe />
            <Link to="/chat">chat-link</Link>
            <Link to="/settings/agent/other/AGENTS.md">other-agent-link</Link>
            <AgentFilesRoute />
          </>
        ),
      },
      { path: '/chat', element: <div data-testid="chat-page" /> },
    ],
    { initialEntries: [entry] },
  )

  const utils = render(
    <AuthContext.Provider value={authValue}>
      <AppLogicContext.Provider value={logicValue}>
        <RouterProvider router={router} />
      </AppLogicContext.Provider>
    </AuthContext.Provider>,
  )

  const path = () => utils.container.querySelector('[data-testid="location"]')?.textContent
  const editor = () => utils.container.querySelector('textarea') as HTMLTextAreaElement | null
  const fileButton = (name: string) =>
    Array.from(utils.container.querySelectorAll('button')).find(
      (button) => button.textContent === name,
    ) as HTMLButtonElement | undefined
  const buttonByText = (text: string) =>
    Array.from(utils.container.querySelectorAll('button')).find(
      (button) => button.textContent === text,
    ) as HTMLButtonElement | undefined

  const chatLink = () => linkByText('chat-link')
  const otherAgentLink = () => linkByText('other-agent-link')

  const linkByText = (text: string) =>
    Array.from(utils.container.querySelectorAll('a')).find(
      (link) => link.textContent === text,
    ) as HTMLAnchorElement

  return {
    ...utils,
    api,
    router,
    path,
    editor,
    fileButton,
    buttonByText,
    chatLink,
    otherAgentLink,
  }
}

async function waitForEditor(utils: ReturnType<typeof renderPage>, expected: string) {
  return waitFor(() => {
    const element = utils.editor()
    if (!element) throw new Error('editor not rendered')
    if (element.value !== expected) throw new Error(`editor still shows "${element.value}"`)
    return element
  })
}

beforeEach(() => {
  saves = []
})

afterEach(() => cleanup())

describe('AgentFilesPage — unsaved file drafts survive navigation or are confirmed', () => {
  test('leaving the page with a dirty file asks before dropping the edit', async () => {
    const utils = renderPage()
    const editor = await waitForEditor(utils, 'agents instructions')

    fireEvent.change(editor, { target: { value: 'agents instructions edited' } })
    await waitFor(() => expect(utils.buttonByText(tr('agentFiles.discard'))).toBeDefined())

    fireEvent.click(utils.chatLink())

    await waitFor(() =>
      expect(utils.container.textContent).toContain(tr('agentFiles.discardChangesTitle')),
    )
    expect(utils.path()).toBe('/settings/agent/coder/AGENTS.md')

    fireEvent.click(utils.buttonByText(tr('agentFiles.stay')) as HTMLButtonElement)
    await waitFor(() =>
      expect(utils.container.textContent).not.toContain(tr('agentFiles.discardChangesTitle')),
    )
    expect(utils.path()).toBe('/settings/agent/coder/AGENTS.md')
    expect(utils.editor()?.value).toBe('agents instructions edited')

    fireEvent.click(utils.chatLink())
    await waitFor(() =>
      expect(utils.container.textContent).toContain(tr('agentFiles.discardChangesTitle')),
    )
    fireEvent.click(utils.buttonByText(tr('agentFiles.discardAndLeave')) as HTMLButtonElement)

    await waitFor(() =>
      expect(utils.container.querySelector('[data-testid="chat-page"]')).not.toBeNull(),
    )
  })

  test('switching files while dirty does not ask', async () => {
    const utils = renderPage()
    const editor = await waitForEditor(utils, 'agents instructions')

    fireEvent.change(editor, { target: { value: 'agents instructions edited' } })
    fireEvent.click(utils.fileButton('SOUL.md') as HTMLButtonElement)

    await waitFor(() => expect(utils.path()).toBe('/settings/agent/coder/SOUL.md'))
    expect(utils.container.textContent).not.toContain(tr('agentFiles.discardChangesTitle'))
    await waitFor(() => expect(utils.editor()?.value).toBe('soul instructions'))
  })

  test('a dirty file blocks the browser from closing the tab, until it is discarded', async () => {
    const utils = renderPage()
    const editor = await waitForEditor(utils, 'agents instructions')

    fireEvent.change(editor, { target: { value: 'edited' } })
    await waitFor(() => expect(utils.buttonByText(tr('agentFiles.discard'))).toBeDefined())

    const dirtyUnload = new window.Event('beforeunload', { cancelable: true })
    window.dispatchEvent(dirtyUnload)
    expect(dirtyUnload.defaultPrevented).toBe(true)

    fireEvent.click(utils.buttonByText(tr('agentFiles.discard')) as HTMLButtonElement)
    await waitForEditor(utils, 'agents instructions')

    const cleanUnload = new window.Event('beforeunload', { cancelable: true })
    window.dispatchEvent(cleanUnload)
    expect(cleanUnload.defaultPrevented).toBe(false)
  })

  test('a save that lands after a file switch does not mark the new file modified', async () => {
    let resolveSave: (() => void) | null = null
    const pendingSave = new Promise<void>((resolve) => {
      resolveSave = resolve
    })

    const utils = renderPage('/settings/agent/coder/AGENTS.md', {
      agentFileSave: async (agentId: string, fileName: string, content: string) => {
        saves.push({ agentId, fileName, content })
        await pendingSave
        return {}
      },
    })

    const editor = await waitForEditor(utils, 'agents instructions')
    fireEvent.change(editor, { target: { value: 'agents instructions edited' } })
    await waitFor(() => expect(utils.buttonByText(tr('agentFiles.discard'))).toBeDefined())

    const saveButton = Array.from(utils.container.querySelectorAll('button')).find(
      (button) => button.textContent === tr('common.save') && !button.hasAttribute('disabled'),
    ) as HTMLButtonElement
    fireEvent.click(saveButton)

    fireEvent.click(utils.fileButton('SOUL.md') as HTMLButtonElement)
    await waitFor(() => expect(utils.path()).toBe('/settings/agent/coder/SOUL.md'))
    await waitFor(() => expect(utils.editor()?.value).toBe('soul instructions'))

    await act(async () => {
      resolveSave?.()
      await pendingSave
    })

    await waitFor(() => expect(saves.length).toBe(1))
    expect(saves[0]).toEqual({
      agentId: 'coder',
      fileName: 'AGENTS.md',
      content: 'agents instructions edited',
    })

    expect(utils.container.textContent).not.toContain(tr('agentFiles.unsavedChanges'))
    expect(utils.buttonByText(tr('agentFiles.discard'))).toBeUndefined()
    expect(utils.editor()?.value).toBe('soul instructions')
  })

  test('a draft typed while a save is in flight survives the save landing', async () => {
    let resolveSave: (() => void) | null = null
    const pendingSave = new Promise<void>((resolve) => {
      resolveSave = resolve
    })

    const utils = renderPage('/settings/agent/coder/AGENTS.md', {
      agentFileSave: async (agentId: string, fileName: string, content: string) => {
        saves.push({ agentId, fileName, content })
        await pendingSave
        return {}
      },
    })

    const editor = await waitForEditor(utils, 'agents instructions')
    fireEvent.change(editor, { target: { value: 'agents instructions edited' } })
    await waitFor(() => expect(utils.buttonByText(tr('agentFiles.discard'))).toBeDefined())

    const saveButton = Array.from(utils.container.querySelectorAll('button')).find(
      (button) => button.textContent === tr('common.save') && !button.hasAttribute('disabled'),
    ) as HTMLButtonElement
    fireEvent.click(saveButton)

    fireEvent.change(utils.editor() as HTMLTextAreaElement, {
      target: { value: 'typing while the save is in flight' },
    })
    fireEvent.click(utils.fileButton('SOUL.md') as HTMLButtonElement)
    await waitFor(() => expect(utils.path()).toBe('/settings/agent/coder/SOUL.md'))

    await act(async () => {
      resolveSave?.()
      await pendingSave
    })

    await waitFor(() => expect(saves.length).toBe(1))
    expect(saves[0].content).toBe('agents instructions edited')

    expect(utils.container.textContent).toContain(tr('agentFiles.unsavedChanges'))

    fireEvent.click(utils.fileButton('AGENTS.md') as HTMLButtonElement)
    await waitFor(() => expect(utils.path()).toBe('/settings/agent/coder/AGENTS.md'))
    await waitFor(() => expect(utils.editor()?.value).toBe('typing while the save is in flight'))
    expect(utils.buttonByText(tr('agentFiles.discard'))).toBeDefined()
  })

  test('discarding a leave to another agent drops the drafts of the previous agent', async () => {
    const utils = renderPage('/settings/agent/coder/AGENTS.md', {
      agentFile: async (agentId: string, fileName: string) => ({
        content: `${agentId}:${fileName}`,
      }),
    })

    const editor = await waitForEditor(utils, 'coder:AGENTS.md')
    fireEvent.change(editor, { target: { value: 'coder AGENTS draft' } })
    fireEvent.click(utils.fileButton('SOUL.md') as HTMLButtonElement)
    await waitForEditor(utils, 'coder:SOUL.md')

    fireEvent.click(utils.otherAgentLink())
    await waitFor(() =>
      expect(utils.container.textContent).toContain(tr('agentFiles.discardChangesTitle')),
    )
    expect(utils.path()).toBe('/settings/agent/coder/SOUL.md')

    fireEvent.click(utils.buttonByText(tr('agentFiles.discardAndLeave')) as HTMLButtonElement)

    await waitFor(() => expect(utils.path()).toBe('/settings/agent/other/AGENTS.md'))
    await waitForEditor(utils, 'other:AGENTS.md')
    expect(utils.container.textContent).not.toContain(tr('agentFiles.unsavedChanges'))
    expect(utils.buttonByText(tr('agentFiles.discard'))).toBeUndefined()

    fireEvent.click(utils.fileButton('SOUL.md') as HTMLButtonElement)
    await waitForEditor(utils, 'other:SOUL.md')
    expect(utils.container.querySelector(`[title="${tr('settings.modified')}"]`)).toBeNull()

    fireEvent.click(utils.fileButton('AGENTS.md') as HTMLButtonElement)
    await waitForEditor(utils, 'other:AGENTS.md')
    expect(utils.container.textContent).not.toContain(tr('agentFiles.unsavedChanges'))
  })
})
async function expectAgentFilesStay(
  utils: ReturnType<typeof renderPage>,
  dismiss: (container: HTMLElement) => void,
) {
  const editor = await waitForEditor(utils, 'agents instructions')
  fireEvent.change(editor, { target: { value: 'agents instructions edited' } })
  await waitFor(() => expect(utils.buttonByText(tr('agentFiles.discard'))).toBeDefined())

  fireEvent.click(utils.chatLink())
  await waitFor(() =>
    expect(utils.container.textContent).toContain(tr('agentFiles.discardChangesTitle')),
  )

  act(() => dismiss(utils.container))

  await waitFor(() =>
    expect(utils.container.textContent).not.toContain(tr('agentFiles.discardChangesTitle')),
  )
  expect(utils.path()).toBe('/settings/agent/coder/AGENTS.md')
  expect(utils.container.querySelector('[data-testid="chat-page"]')).toBeNull()
  expect(utils.editor()?.value).toBe('agents instructions edited')
}

const agentFilesBackdrop = (container: HTMLElement) =>
  container.querySelector('div[aria-hidden="true"].absolute.inset-0') as HTMLElement | null

describe('AgentFilesPage — dismissing the leave modal keeps the draft', () => {
  test('Escape keeps the draft and stays on the page', async () => {
    const utils = renderPage()

    await expectAgentFilesStay(utils, () => {
      fireEvent.keyDown(document, { key: 'Escape' })
    })
  })

  test('a click on the backdrop keeps the draft and stays on the page', async () => {
    const utils = renderPage()

    await expectAgentFilesStay(utils, (container) => {
      const backdrop = agentFilesBackdrop(container)
      if (!backdrop) throw new Error('modal backdrop not rendered')
      fireEvent.click(backdrop)
    })
  })
})
