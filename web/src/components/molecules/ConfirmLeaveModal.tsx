import { useTranslation } from 'react-i18next'
import { Button, Modal } from '../atoms'

export type LeaveScope = 'settings' | 'agentFiles'

const SCOPE_COPY = {
  settings: {
    title: 'settings.unsavedChanges',
    body: 'settings.leaveGuard.body',
    stay: 'settings.leaveGuard.stay',
    discard: 'settings.leaveGuard.discard',
    stayTestId: 'settings-leave-stay',
    discardTestId: 'settings-leave-discard',
  },
  agentFiles: {
    title: 'agentFiles.discardChangesTitle',
    body: 'agentFiles.discardChangesMessage',
    stay: 'agentFiles.stay',
    discard: 'agentFiles.discardAndLeave',
    stayTestId: 'agentFiles-leave-stay',
    discardTestId: 'agentFiles-leave-discard',
  },
} as const

type Props = {
  scope: LeaveScope
  isOpen: boolean
  onStay: () => void
  onDiscard: () => void
}

export function ConfirmLeaveModal({ scope, isOpen, onStay, onDiscard }: Props) {
  const { t } = useTranslation()
  const copy = SCOPE_COPY[scope]

  return (
    <Modal isOpen={isOpen} onClose={onStay} title={t(copy.title)} size="sm">
      <div className="flex flex-col gap-4 p-6">
        <p className="text-sm text-text-secondary">{t(copy.body)}</p>
        <div className="flex items-center justify-end gap-2">
          <Button
            variant="ghost"
            size="md"
            type="button"
            data-testid={copy.stayTestId}
            onClick={onStay}
          >
            {t(copy.stay)}
          </Button>
          <Button
            variant="primary"
            size="md"
            type="button"
            data-testid={copy.discardTestId}
            onClick={onDiscard}
          >
            {t(copy.discard)}
          </Button>
        </div>
      </div>
    </Modal>
  )
}
