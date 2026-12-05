import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useBlocker, useNavigate, useParams } from 'react-router-dom'
import { useAppLogicContext } from '../../contexts/AppLogicContext'
import { useAuthContext } from '../../contexts/AuthContext'
import { isAgentFilesRoute } from '../../lib/agentFilesRoute'
import type { AgentFileInfo } from '../../lib/types'
import { Modal } from '../atoms'
import { SettingsHeader } from '../molecules'
import { Sidebar } from '../organisms/Sidebar'

type DirtyMap = Record<string, string | null>

export function AgentFilesPage() {
  const { agentId, fileName } = useParams<{ agentId: string; fileName?: string }>()
  const { t } = useTranslation()
  const { api } = useAuthContext()
  const { sidebarOpen, mobileSidebarOpen, onCloseMobileSidebar, onOpenMobileSidebar } =
    useAppLogicContext()
  const navigate = useNavigate()

  const [files, setFiles] = useState<AgentFileInfo[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [activeFile, setActiveFile] = useState<string | null>(null)
  const [content, setContent] = useState('')
  const [originalContent, setOriginalContent] = useState('')
  const [saving, setSaving] = useState(false)
  const [showMobileFileList, setShowMobileFileList] = useState(true)
  const dirtyFilesRef = useRef<DirtyMap>({})
  const contentRequestRef = useRef(0)
  const activeFileRef = useRef<string | null>(null)

  const selectFile = useCallback((name: string) => {
    activeFileRef.current = name
    setActiveFile(name)
  }, [])

  // biome-ignore lint/correctness/useExhaustiveDependencies: activeFile is intentionally excluded to avoid re-triggering on mount
  useEffect(() => {
    if (!agentId) return
    ;(async () => {
      try {
        setLoading(true)
        setError(null)
        const res = await api.agentFiles(agentId)
        setFiles(res.files)
        if (!activeFile && res.files.length > 0) {
          const requested = fileName ? res.files.find((f) => f.name === fileName)?.name : undefined
          selectFile(requested ?? res.files[0].name)
        }
      } catch (e) {
        setError((e as Error).message || t('agentFiles.loadFilesError'))
      } finally {
        setLoading(false)
      }
    })()
  }, [agentId])

  // biome-ignore lint/correctness/useExhaustiveDependencies: api is stable, dirtyFilesRef is intentionally excluded
  useEffect(() => {
    if (!agentId || !activeFile) return
    const requestId = ++contentRequestRef.current

    const cached = dirtyFilesRef.current[activeFile]
    if (cached !== undefined && cached !== null) {
      ;(async () => {
        try {
          setError(null)
          const res = await api.agentFile(agentId, activeFile)
          if (requestId !== contentRequestRef.current) return
          setOriginalContent(res.content || '')
          setContent(cached)
        } catch (e) {
          if (requestId !== contentRequestRef.current) return
          setError((e as Error).message || t('agentFiles.loadFileError'))
        }
      })()
      return
    }
    ;(async () => {
      try {
        setContent('')
        setError(null)
        const res = await api.agentFile(agentId, activeFile)
        if (requestId !== contentRequestRef.current) return
        setContent(res.content || '')
        setOriginalContent(res.content || '')
      } catch (e) {
        if (requestId !== contentRequestRef.current) return
        setError((e as Error).message || t('agentFiles.loadFileError'))
      }
    })()
  }, [agentId, activeFile])

  const isDirty = content !== originalContent

  const handleFileSelect = useCallback(
    (name: string) => {
      if (isDirty) {
        dirtyFilesRef.current = {
          ...dirtyFilesRef.current,
          ...(activeFile && { [activeFile]: content !== originalContent ? content : null }),
        }
      }
      selectFile(name)
      setShowMobileFileList(false)
      if (agentId) {
        navigate(`/settings/agent/${encodeURIComponent(agentId)}/${encodeURIComponent(name)}`, {
          replace: true,
        })
      }
    },
    [activeFile, isDirty, content, originalContent, agentId, navigate, selectFile],
  )

  const handleSave = async () => {
    const savedFile = activeFile
    if (!agentId || !savedFile || !isDirty) return
    const savedContent = content
    try {
      setSaving(true)
      setError(null)
      await api.agentFileSave(agentId, savedFile, savedContent)
      dirtyFilesRef.current = { ...dirtyFilesRef.current, [savedFile]: null }
      if (activeFileRef.current === savedFile) {
        setOriginalContent(savedContent)
      }
    } catch (e) {
      setError((e as Error).message || t('agentFiles.saveError'))
    } finally {
      setSaving(false)
    }
  }

  const handleDiscard = () => {
    setContent(originalContent)
    dirtyFilesRef.current = { ...dirtyFilesRef.current, ...(activeFile && { [activeFile]: null }) }
  }

  const hasAnyDirty =
    isDirty || Object.values(dirtyFilesRef.current).some((v) => v !== null && v !== undefined)

  const blocker = useBlocker(
    ({ nextLocation }) => hasAnyDirty && !isAgentFilesRoute(nextLocation.pathname, agentId),
  )

  const stayOnPage = () => {
    if (blocker.state === 'blocked') blocker.reset()
  }

  const leavePage = () => {
    if (blocker.state === 'blocked') blocker.proceed()
  }

  useEffect(() => {
    if (!hasAnyDirty) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [hasAnyDirty])

  const btnCls = 'rounded px-3 py-1.5 text-xs font-medium transition-colors disabled:opacity-40'
  const btnPrimary = `${btnCls} bg-accent-primary text-text-on-accent hover:bg-accent-hover`
  const btnSecondary = `${btnCls} bg-background-tertiary text-text-secondary hover:bg-surface-hover`
  const btnDanger = `${btnCls} bg-state-error/10 text-state-error hover:bg-state-error/20`

  return (
    <div className="flex app-shell bg-background-primary text-text-primary">
      <Sidebar
        collapsed={!sidebarOpen}
        mobileOpen={mobileSidebarOpen}
        onClose={() => onCloseMobileSidebar()}
      />
      <main className="flex flex-1 flex-col overflow-hidden">
        <SettingsHeader
          onOpenMobileSidebar={onOpenMobileSidebar}
          configPath={`Agent: ${agentId}`}
        />

        {loading ? (
          <div className="flex flex-1 items-center justify-center">
            <div className="text-sm text-text-secondary">
              {t('agentFiles.loadingFiles', 'Loading files...')}
            </div>
          </div>
        ) : error ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6">
            <p className="text-sm text-state-error">{error}</p>
            <button
              type="button"
              onClick={() => navigate('/settings/agents')}
              className={btnSecondary}
            >
              {t('agentFiles.backToAgents', 'Back to Agents')}
            </button>
          </div>
        ) : (
          <div className="flex flex-1 overflow-hidden relative">
            <div
              className={`absolute inset-y-0 left-0 w-full md:relative md:w-48 flex-shrink-0 border-r border-border bg-background-tertiary overflow-y-auto transition-transform duration-300 ease-in-out md:transform-none md:translate-x-0 z-10 ${
                showMobileFileList ? 'translate-x-0' : '-translate-x-full'
              }`}
            >
              <div className="p-3">
                <button
                  type="button"
                  onClick={() => navigate('/settings/agents')}
                  className="mb-3 text-xs text-text-tertiary hover:text-text-primary transition-colors flex items-center gap-1"
                >
                  <svg
                    width="12"
                    height="12"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2"
                  >
                    <title>{t('common.back')}</title>
                    <polyline points="15 18 9 12 15 6" />
                  </svg>
                  {t('agentFiles.backToAgents', 'Back to Agents')}
                </button>
                <p className="text-xs font-medium text-text-tertiary uppercase tracking-wider mb-2">
                  {t('agentFiles.contextFiles', 'Context Files')}
                </p>
              </div>
              {files.map((f) => {
                const cached = dirtyFilesRef.current[f.name]
                const fileDirty =
                  activeFile === f.name ? isDirty : cached !== null && cached !== undefined
                return (
                  <button
                    key={f.name}
                    type="button"
                    onClick={() => handleFileSelect(f.name)}
                    className={`w-full text-left px-3 py-2 text-xs transition-colors flex items-center justify-between ${
                      activeFile === f.name
                        ? 'bg-accent-subtle text-accent-primary border-l-2 border-accent-primary'
                        : 'text-text-secondary hover:bg-surface-hover border-l-2 border-transparent'
                    }`}
                  >
                    <span className="truncate">{f.name}</span>
                    {fileDirty && (
                      <span
                        className="ml-1 w-2 h-2 rounded-full bg-state-warning flex-shrink-0"
                        title={t('settings.modified')}
                      />
                    )}
                  </button>
                )
              })}
            </div>

            <div
              className={`absolute inset-y-0 right-0 w-full md:relative md:flex-1 bg-background-primary flex flex-col overflow-hidden transition-transform duration-300 ease-in-out md:transform-none md:translate-x-0 z-20 ${
                showMobileFileList ? 'translate-x-full' : 'translate-x-0'
              }`}
            >
              <div className="flex items-center justify-between px-4 py-2 border-b border-border bg-background-secondary">
                <div className="flex items-center gap-3 min-w-0">
                  <button
                    type="button"
                    onClick={() => setShowMobileFileList(true)}
                    className="flex md:hidden items-center gap-1 text-xs text-text-secondary hover:text-text-primary px-2 py-1 rounded bg-background-tertiary border border-border flex-shrink-0 mr-1"
                  >
                    <svg
                      width="12"
                      height="12"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="2"
                      className="flex-shrink-0"
                    >
                      <title>{t('common.back')}</title>
                      <polyline points="15 18 9 12 15 6" />
                    </svg>
                    {t('agentFiles.files', 'Files')}
                  </button>
                  <span className="text-sm font-medium text-text-primary truncate">
                    {activeFile}
                  </span>
                  {isDirty && (
                    <span className="text-xs text-state-warning flex-shrink-0">
                      {t('settings.modified')}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-2">
                  {isDirty && (
                    <button type="button" onClick={handleDiscard} className={btnDanger}>
                      {t('agentFiles.discard', 'Discard')}
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={handleSave}
                    disabled={!isDirty || saving}
                    className={btnPrimary}
                  >
                    {saving ? t('common.saving') : t('common.save')}
                  </button>
                </div>
              </div>

              <div className="flex-1 overflow-hidden">
                <textarea
                  value={content}
                  onChange={(e) => setContent(e.target.value)}
                  className="w-full h-full resize-none bg-background-primary text-text-primary font-mono text-sm p-4 leading-relaxed outline-none border-0 focus:ring-0 placeholder-text-tertiary"
                  placeholder={t('agentFiles.fileContentPlaceholder', 'File content...')}
                  spellCheck={false}
                />
              </div>

              <div className="flex items-center justify-between px-4 py-1.5 border-t border-border bg-background-secondary text-xs text-text-tertiary">
                <span>{t('agentFiles.chars', { count: content.length })}</span>
                <span>
                  {t('agentFiles.lines', {
                    count: content.length === 0 ? 0 : content.split(/\n/).length,
                  })}
                </span>
              </div>
            </div>
          </div>
        )}

        <Modal
          isOpen={blocker.state === 'blocked'}
          onClose={stayOnPage}
          title={t('agentFiles.discardChangesTitle')}
          size="sm"
        >
          <div className="space-y-4 p-6">
            <p className="text-sm text-text-secondary">{t('agentFiles.discardChangesMessage')}</p>
            <div className="flex justify-end gap-2">
              <button type="button" onClick={stayOnPage} className={btnSecondary}>
                {t('agentFiles.stay')}
              </button>
              <button type="button" onClick={leavePage} className={btnDanger}>
                {t('agentFiles.discardAndLeave')}
              </button>
            </div>
          </div>
        </Modal>

        {hasAnyDirty && !loading && (
          <div className="flex items-center justify-between px-4 py-2 border-t border-state-warning/30 bg-state-warning/10">
            <span className="text-xs text-state-warning">
              {t('agentFiles.unsavedChanges', 'You have unsaved changes')}
            </span>
            <button
              type="button"
              onClick={handleSave}
              disabled={!isDirty || saving}
              className={btnPrimary}
            >
              {saving ? t('common.saving') : t('agentFiles.saveCurrentFile', 'Save Current File')}
            </button>
          </div>
        )}
      </main>
    </div>
  )
}
