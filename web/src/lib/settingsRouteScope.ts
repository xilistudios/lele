export function keepsSettingsDraft(pathname: string): boolean {
  if (pathname === '/settings') return true
  if (!pathname.startsWith('/settings/')) return false
  return !pathname.startsWith('/settings/agent/')
}
