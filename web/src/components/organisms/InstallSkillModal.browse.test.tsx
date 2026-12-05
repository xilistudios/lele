import '../../test/setup'
import { describe, expect, test } from 'bun:test'
import { fireEvent, render } from '@testing-library/react'
import type { ComponentProps } from 'react'
import type { AvailableSkill } from '../../lib/types'
import i18n from '../../test/i18n'
import { InstallSkillModal } from './InstallSkillModal'

const SEARCH_PLACEHOLDER = i18n.t('skills.searchSkills') as string

type Props = ComponentProps<typeof InstallSkillModal>

const SKILL_WITHOUT_TAGS = {
  name: 'memory',
  repository: 'xilistudios/awesome-lele/skills/memory',
  description: 'Keep the agent memory tidy',
  author: 'xilistudios',
} as unknown as AvailableSkill

const SKILL_WITH_TAGS: AvailableSkill = {
  name: 'tmux',
  repository: 'xilistudios/awesome-lele/skills/tmux',
  description: 'Remote-control tmux',
  author: 'xilistudios',
  tags: ['cli', 'terminal'],
}

function setup(overrides: Partial<Props> = {}) {
  return render(
    <InstallSkillModal
      isOpen
      onClose={() => {}}
      availableSkills={[]}
      isAvailableLoading={false}
      isInstalling={false}
      isScanning={false}
      scanResults={null}
      onInstall={() => {}}
      onScan={async () => null}
      onInstallBatch={() => {}}
      onClearScan={() => {}}
      {...overrides}
    />,
  )
}

function searchInput(utils: ReturnType<typeof setup>): HTMLInputElement {
  return utils.getByPlaceholderText(SEARCH_PLACEHOLDER) as HTMLInputElement
}

describe('InstallSkillModal — skills without tags', () => {
  test('renders a catalog entry whose tags arrived as null', () => {
    const utils = setup({ availableSkills: [SKILL_WITHOUT_TAGS] })

    expect(utils.getByText('memory')).toBeTruthy()
    expect(utils.queryByText('cli')).toBeNull()
  })

  test('searching does not throw when the catalog entry has no tags', () => {
    const utils = setup({ availableSkills: [SKILL_WITHOUT_TAGS, SKILL_WITH_TAGS] })

    fireEvent.change(searchInput(utils), { target: { value: 'memory' } })

    expect(utils.getByText('memory')).toBeTruthy()
    expect(utils.queryByText('tmux')).toBeNull()
  })

  test('searching still matches tags when they are present', () => {
    const utils = setup({ availableSkills: [SKILL_WITHOUT_TAGS, SKILL_WITH_TAGS] })

    fireEvent.change(searchInput(utils), { target: { value: 'terminal' } })

    expect(utils.getByText('tmux')).toBeTruthy()
    expect(utils.queryByText('memory')).toBeNull()
  })
})