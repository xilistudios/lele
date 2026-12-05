import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router-dom'
import { useAppLogicContext } from '../../contexts/AppLogicContext'
import { useAuthContext } from '../../contexts/AuthContext'
import { groupSessionsByTime, useChatFilters } from '../../hooks/useChatFilters'
import { useInfiniteScroll } from '../../hooks/useInfiniteScroll'
import type { ChatSession, SessionKind } from '../../lib/types'
import { SidebarToggleIcon } from '../atoms/Icons'
import { ChatSearchBar } from '../molecules/ChatSearchBar'
import { ChatListView } from '../organisms/ChatListView'
import { Sidebar } from '../organisms/Sidebar'

type KindTab = 'all' | SessionKind

const KIND_TABS: KindTab[] = ['all', 'chat', 'heartbeat', 'cron', 'cron-spawn', 'subagent']

export const CHAT_PAGE_SIZE = 20

export function ChatHistoryPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { api } = useAuthContext()
  const {
    sessions,
    currentSessionKey,
    sidebarOpen,
    mobileSidebarOpen,
    onCloseMobileSidebar,
    onOpenMobileSidebar,
    processingSessions,
    onSelectSession,
    onDeleteSession,
  } = useAppLogicContext()

  const [activeKind, setActiveKind] = useState<KindTab>('all')
  const [allFetchedSessions, setAllFetchedSessions] = useState<ChatSession[]>([])
  const [nextOffset, setNextOffset] = useState(0)
  const [loading, setLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [hasMore, setHasMore] = useState(false)
  const [total, setTotal] = useState(0)
  const [refreshKey, setRefreshKey] = useState(0)
  const kindRef = useRef<KindTab>(activeKind)

  useEffect(() => {
    kindRef.current = activeKind
  }, [activeKind])

  useEffect(() => {
    void refreshKey
    let cancelled = false
    setLoading(true)
    setLoadError(null)
    setAllFetchedSessions([])
    setNextOffset(0)
    setHasMore(false)
    setTotal(0)
    const kindParam = activeKind === 'all' ? undefined : activeKind
    api
      .sessions(undefined, kindParam, true, { offset: 0, limit: CHAT_PAGE_SIZE })
      .then((data) => {
        if (!cancelled) {
          setAllFetchedSessions(data?.sessions ?? [])
          setNextOffset(data?.sessions?.length ?? 0)
          setHasMore(data?.has_more ?? false)
          setTotal(data?.total ?? 0)
        }
      })
      .catch((err) => {
        if (!cancelled) setLoadError((err as Error).message)
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [api, activeKind, refreshKey])

  const loadMore = useCallback(async () => {
    if (loadingMore || !hasMore) return
    const requestedKind = activeKind
    const kindParam = requestedKind === 'all' ? undefined : requestedKind
    setLoadingMore(true)
    try {
      const data = await api.sessions(undefined, kindParam, true, {
        offset: nextOffset,
        limit: CHAT_PAGE_SIZE,
      })
      if (kindRef.current !== requestedKind) return
      if (data?.sessions?.length) {
        setAllFetchedSessions((prev) => [...prev, ...data.sessions])
        setNextOffset((offset) => offset + data.sessions.length)
      }
      setHasMore(data?.has_more ?? false)
      setTotal(data?.total ?? 0)
    } catch (err) {
      if (kindRef.current !== requestedKind) return
      setLoadError((err as Error).message)
    } finally {
      setLoadingMore(false)
    }
  }, [api, activeKind, nextOffset, hasMore, loadingMore])

  const allSessions = useMemo(() => {
    const kindFiltered =
      activeKind === 'all' ? sessions : sessions.filter((s) => s.kind === activeKind)
    const byKey = new Map<string, ChatSession>()
    for (const s of kindFiltered) byKey.set(s.key, s)
    for (const s of allFetchedSessions) {
      if (activeKind !== 'all' && s.kind !== activeKind) continue
      if (!byKey.has(s.key)) byKey.set(s.key, s)
    }
    return Array.from(byKey.values())
  }, [sessions, allFetchedSessions, activeKind])

  const { query, setQuery, sortMode, setSortMode, filteredSessions } = useChatFilters(allSessions, {
    includeEmpty: true,
  })

  const {
    visibleCount,
    hasMore: hasMoreToReveal,
    sentinelRef,
  } = useInfiniteScroll({
    total: filteredSessions.length,
    pageSize: CHAT_PAGE_SIZE,
    resetKey: `${activeKind}|${sortMode}|${query}`,
  })

  const visibleGroups = useMemo(
    () => groupSessionsByTime(filteredSessions.slice(0, visibleCount)),
    [filteredSessions, visibleCount],
  )

  const searching = query.trim().length > 0

  useEffect(() => {
    if (searching || loadError || loading || loadingMore || !hasMore) return
    if (filteredSessions.length === 0 || visibleCount < filteredSessions.length) return
    void loadMore()
  }, [
    searching,
    loadError,
    loading,
    loadingMore,
    hasMore,
    visibleCount,
    filteredSessions.length,
    loadMore,
  ])

  const handleSelect = useCallback(
    (key: string) => {
      if (key.startsWith('subagent:')) return
      onSelectSession(key)
      navigate(`/chat/${encodeURIComponent(key)}`)
    },
    [onSelectSession, navigate],
  )

  const handleDelete = useCallback(
    async (key: string) => {
      await onDeleteSession(key)
      const wasFetched = allFetchedSessions.some((session) => session.key === key)
      setAllFetchedSessions((prev) => prev.filter((session) => session.key !== key))
      if (wasFetched) setNextOffset((offset) => Math.max(0, offset - 1))
    },
    [onDeleteSession, allFetchedSessions],
  )

  const handleClear = useCallback(
    async (key: string) => {
      try {
        await api.clearSession(key)
      } catch {}
    },
    [api],
  )

  return (
    <div className="flex app-shell bg-background-primary text-text-primary">
      <Sidebar
        collapsed={!sidebarOpen}
        mobileOpen={mobileSidebarOpen}
        onClose={() => onCloseMobileSidebar()}
      />
      <main className="flex flex-1 flex-col overflow-hidden">
        <div className="flex items-center justify-between border-b border-border px-4 py-4 md:px-6">
          <div className="flex items-center gap-2 md:gap-3 min-w-0">
            <button
              type="button"
              onClick={onOpenMobileSidebar}
              className="flex md:hidden items-center justify-center rounded-md p-1.5 text-text-secondary hover:bg-surface-hover hover:text-text-primary transition-colors mr-1"
              aria-label={t('chat.toggleSidebar')}
            >
              <SidebarToggleIcon size={20} />
            </button>
            <div className="min-w-0">
              <h1 className="text-lg font-semibold text-text-primary truncate">
                {t('chat.allChats')}
              </h1>
              <p className="text-sm text-text-tertiary truncate">
                {t('chat.totalSessions', { count: total || allSessions.length })}
              </p>
            </div>
          </div>
          <ChatSearchBar
            query={query}
            onQueryChange={setQuery}
            sortMode={sortMode}
            onSortChange={setSortMode}
            inputClassName="w-64"
          />
        </div>

        <div className="flex flex-wrap items-center gap-2 border-b border-border px-4 py-2 md:px-6">
          {KIND_TABS.map((kind) => (
            <button
              key={kind}
              type="button"
              onClick={() => setActiveKind(kind)}
              className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                activeKind === kind
                  ? 'border-focus/50 bg-focus/20 text-focus'
                  : 'border-border bg-background-secondary text-text-secondary hover:bg-surface-hover hover:text-text-primary'
              }`}
            >
              {t(`chat.filterKind.${kind}`)}
            </button>
          ))}
        </div>

        <div className="flex-1 overflow-y-auto px-6 py-4">
          {loading && allSessions.length === 0 ? (
            <div className="flex h-64 items-center justify-center">
              <div className="h-8 w-8 animate-spin rounded-full border-2 border-focus border-t-transparent" />
            </div>
          ) : loadError && allSessions.length === 0 ? (
            <div className="flex h-64 flex-col items-center justify-center gap-3 text-sm text-state-warning">
              <span>{t('chat.loadError', { error: loadError })}</span>
              <button
                type="button"
                onClick={() => setRefreshKey((k) => k + 1)}
                className="rounded-lg border border-border bg-background-secondary px-4 py-2 text-sm font-medium text-text-secondary transition-colors hover:bg-surface-hover hover:text-text-primary"
              >
                {t('common.retry', 'Retry')}
              </button>
            </div>
          ) : (
            <div className="mx-auto max-w-4xl">
              {loadError && (
                <div className="mb-3 flex items-center justify-between gap-3 rounded-lg border border-state-error/30 bg-state-error/10 px-4 py-2 text-xs text-state-error">
                  <span>{t('chat.loadError', { error: loadError })}</span>
                  <button
                    type="button"
                    onClick={() => {
                      setLoadError(null)
                      if (hasMore) void loadMore()
                    }}
                    className="shrink-0 rounded border border-state-error/40 px-2 py-1 font-medium text-state-error transition-colors hover:bg-state-error/10"
                  >
                    {t('common.retry', 'Retry')}
                  </button>
                </div>
              )}
              {filteredSessions.length === 0 ? (
                <div className="flex h-64 items-center justify-center text-sm text-text-tertiary">
                  {t('chat.noSearchResults')}
                </div>
              ) : (
                <ChatListView
                  groups={visibleGroups}
                  selectedKey={currentSessionKey}
                  processingSessions={processingSessions}
                  onSelect={handleSelect}
                  onDelete={handleDelete}
                  onClear={handleClear}
                />
              )}
              {(hasMoreToReveal || hasMore || loadingMore) && (
                <div ref={sentinelRef} className="flex justify-center py-6">
                  {loadingMore ? (
                    <span className="flex items-center gap-2 text-sm text-text-tertiary">
                      <span className="inline-block h-4 w-4 animate-spin rounded-full border-2 border-focus border-t-transparent" />
                      {t('chat.loadingMore')}
                    </span>
                  ) : searching && hasMore ? (
                    <button
                      type="button"
                      onClick={() => void loadMore()}
                      className="rounded-lg border border-border bg-background-secondary px-4 py-2 text-sm font-medium text-text-secondary transition-colors hover:bg-surface-hover hover:text-text-primary"
                    >
                      {t('chat.loadMore', { loaded: allSessions.length, total })}
                    </button>
                  ) : null}
                </div>
              )}
            </div>
          )}
        </div>
      </main>
    </div>
  )
}
