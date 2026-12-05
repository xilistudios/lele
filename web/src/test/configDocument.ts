export const CHANNEL_NAMES = [
  'whatsapp',
  'telegram',
  'feishu',
  'discord',
  'maixcam',
  'qq',
  'dingtalk',
  'slack',
  'line',
  'onebot',
  'native',
]

export const WEB_TOOL_NAMES = ['brave', 'duckduckgo', 'perplexity', 'searxng']

export const channelsBlock = (omit?: string) =>
  Object.fromEntries(
    CHANNEL_NAMES.filter((name) => name !== omit).map((name) => [name, { enabled: false }]),
  )

export const webToolsBlock = (omit?: string) =>
  Object.fromEntries(
    WEB_TOOL_NAMES.filter((name) => name !== omit).map((name) => [name, { enabled: false }]),
  )
