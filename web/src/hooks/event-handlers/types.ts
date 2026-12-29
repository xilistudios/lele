import type { QueryClient } from '@tanstack/react-query'
import type { ChatMessage, GroupInfo, LLMRetryStatus, ToolStatus } from '../../lib/types'
import type { StreamMetrics } from '../useStreamMetrics'

export type ClientEvent = { event: string; data: unknown }

export type InProgressMessage = {
  role: string
  content?: string
  reasoning_content?: string
  message_id?: string
}

export type MessageEventContext = {
  currentSessionKeyRef: React.MutableRefObject<string | null>
  parentSessionKeyRef: React.MutableRefObject<string | null>
  queryClient: QueryClient
  debouncedSessionRefresh: () => void
  setStreamingMessages: React.Dispatch<React.SetStateAction<ChatMessage[]>>
  streamingMessagesRef: React.MutableRefObject<ChatMessage[]>
  setToolStatus: React.Dispatch<React.SetStateAction<ToolStatus | null>>
  setLLMRetryStatus: (status: LLMRetryStatus | null) => void
  setPendingAttachments: React.Dispatch<React.SetStateAction<string[]>>
  setError: (message: string) => void
  setApprovalRequest: (req: unknown) => void
  showApprovalResult: (requestId: string, approved: boolean, command: string) => void
  enqueueChunk: (messageId: string, sessionKey: string, chunk: string, done: boolean) => void
  clearQueue: (messageId: string) => void
  clearAllQueues: () => void
  setStreamMetrics: (metrics: StreamMetrics) => void
  clearStreamMetrics: () => void
  ensureAssistantPlaceholder: (
    messageId: string,
    sessionKey: string,
    chunk?: string,
    isDone?: boolean,
  ) => void
  addProcessingSession: (sessionKey: string) => void
  removeProcessingSession: (sessionKey: string) => void
  syncProcessingSession: (sessionKey: string, processing: boolean) => void
  processingSessionKeyRef: React.MutableRefObject<string | null>
  upsertGroup: (groupId: string, updater: (existing: GroupInfo | undefined) => GroupInfo) => void
  hydrateGroups: (infos: GroupInfo[]) => void
  markActiveGroupsStopped: () => void
  setGroupsEnabled: (enabled: boolean) => void
  setTypingIndicator: (
    indicator: { deviceId: string; deviceName: string; timestamp: number } | null,
  ) => void
}
