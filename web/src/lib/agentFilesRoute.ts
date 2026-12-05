export function isAgentFilesRoute(pathname: string, agentId: string | undefined): boolean {
  if (!agentId) return false

  const segments = pathname.split('/').filter(Boolean)
  if (segments.length < 3 || segments.length > 4) return false
  if (segments[0] !== 'settings' || segments[1] !== 'agent') return false

  const agentSegment = segments[2]
  return agentSegment === agentId || agentSegment === encodeURIComponent(agentId)
}
