import '../../../test/setup'
import { describe, expect, test } from 'bun:test'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import '../../../test/i18n'
import { SettingsProvider } from '../../../contexts/SettingsContext'
import type { SettingsConfigState } from '../../../hooks/useSettingsConfig'
import type { EditableConfig } from '../../../lib/types'
import type { ApiClient } from '../../../services/http/client'
import i18n from '../../../test/i18n'
import { ProvidersSettings } from './ProvidersSettings'

const tr = (key: string) => i18n.t(key) as string

function makeSettingsState(draftConfig: EditableConfig): SettingsConfigState {
  return {
    remoteConfig: null,
    draftConfig,
    metadata: null,
    dirtyPaths: new Set(),
    validationErrors: [],
    saveState: 'idle',
    saveError: null,
    updateField: () => {},
    updateSecretField: () => {},
    replaceDraft: () => {},
    reset: () => {},
    validate: async () => true,
    save: async () => true,
    isDirty: false,
    isLoading: false,
    isReloading: false,
    hasErrors: false,
  }
}

function makeApi(): ApiClient {
  return {
    models: async () => ({ models: [], model_groups: [] }),
    catalogProviders: async () => ({ providers: [] }),
  } as unknown as ApiClient
}

function renderProviders(providers: unknown) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <SettingsProvider
        settingsState={makeSettingsState({ providers } as unknown as EditableConfig)}
        api={makeApi()}
      >
        <ProvidersSettings />
      </SettingsProvider>
    </QueryClientProvider>,
  )
}

describe('ProvidersSettings — provider entries the server serves with a secret', () => {
  test('renders a provider entry that carries no api_key', () => {
    const { container, getByLabelText } = renderProviders({
      openai: { type: 'openai', api_base: '' },
    })

    expect(container.textContent).toContain(tr('settings.sections.namedProviders'))
    expect((getByLabelText(tr('settings.fields.providerType')) as HTMLInputElement).value).toBe(
      'openai',
    )
    expect(container.textContent).not.toContain(tr('settings.noProviders'))
  })

  test('renders a provider entry whose api_key is null', () => {
    const { container, getByLabelText } = renderProviders({
      openai: { type: 'openai', api_base: '', api_key: null },
    })

    expect((getByLabelText(tr('settings.fields.providerType')) as HTMLInputElement).value).toBe(
      'openai',
    )
    expect(container.textContent).toContain(tr('settings.emptySecretDescription'))
  })
})
