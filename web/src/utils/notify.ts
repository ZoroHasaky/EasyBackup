import type { components } from '@/api/schema'
import type { IconName } from '@/icons/material'

type ChannelType = components['schemas']['NotifyChannelType']

/** 通知渠道的类型，界面上按这个顺序列出（docs/03 §10.1）。 */
export const CHANNEL_TYPES: ChannelType[] = [
  'smtp',
  'wecom',
  'dingtalk',
  'feishu',
  'bark',
  'telegram',
  'ntfy',
  'webhook',
]

export const CHANNEL_ICONS: Record<ChannelType, IconName> = {
  smtp: 'mail',
  wecom: 'chat',
  dingtalk: 'chat',
  feishu: 'chat',
  bark: 'notifications',
  telegram: 'send',
  ntfy: 'notifications',
  webhook: 'webhook',
}
