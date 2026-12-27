// The global activity and Capsule Rerun management (internal/admin/area_gm.go).

export type ActivityMode = 'always' | 'stop' | 'timer' | 'newuser' | 'other'

export interface GlobalActivity {
  id: number
  type: number
  name: string
  mark: string
  shown: boolean
  mode: ActivityMode
  // the time member of activity_template, as JSON text
  time: string
  // what it was before the back-office changed it, time when it wasn't
  original: string
  original_mode: ActivityMode
  overridden: boolean
  start: number
  end: number
  // listed to everybody now
  open: boolean
  // listed whatever its window says
  type_open: boolean
  reruns: number[]
  note: string
  player?: { running: boolean; stop: number; source: 'global' | 'own' }
}

export interface GlobalActivities {
  now: number
  generation: number
  total: number
  all: number
  open_now: number
  changed: number
  types: { type: number; count: number }[]
  reruns: boolean
  items: GlobalActivity[]
}

export interface ActivityFilter {
  q: string
  type: string
  mode: '' | ActivityMode
  open: boolean
  rerun: boolean
  changed: boolean
  commander: string
  offset: number
}

export interface ReloadResult {
  generation: number
  activities: number
  task_activities: number
  packages: number
  timers: number
  reruns: boolean
  changed_windows: number
  changed_packages: number
}

export interface RerunAct {
  id: number
  type: number
  name: string
  hours: number
  known: boolean
  mode: ActivityMode
  open: boolean
}

export interface RerunPackage {
  id: number
  name: string
  special: boolean
  removed: boolean
  client_known: boolean
  acts: RerunAct[]
  picks: number
  picks_now: number
}

export interface RerunTimer {
  id: number
  start: number
  end: number
  open: boolean
}

export interface RerunConfig {
  enabled: boolean
  now: number
  generation: number
  open_timer: number
  client_packages: number
  timers: RerunTimer[]
  packages: RerunPackage[]
}

export interface RerunPick {
  remaster_id: number
  timer_id: number
  name: string
  activated_at: number
  known: boolean
  special: boolean
  current: boolean
  latest: boolean
  acts?: { id: number; name: string; stop: number; running: boolean }[]
}

export interface CommanderRerun {
  enabled: boolean
  open_timer: number
  timer?: RerunTimer
  current?: RerunPick
  picks: RerunPick[]
}

export interface RerunChange {
  kicked: boolean
  change: { removed: number; remaster_id: number; timer_id: number; online: boolean }
}

export const gmKeys = {
  all: ['activities'] as const,
  list: (filter: ActivityFilter) => ['activities', 'list', filter] as const,
  remasters: ['remasters'] as const,
  commander: (id: number) => ['remasters', 'commander', id] as const,
}

export const modeLabels: Record<ActivityMode, string> = {
  always: '常开 always',
  stop: '关闭 stop',
  timer: '定时 timer',
  newuser: '新玩家窗口 newuser',
  other: '其他规则',
}

// the query string of the list
export function listQuery(filter: ActivityFilter, limit: number): string {
  const params = new URLSearchParams()
  if (filter.q.trim()) params.set('q', filter.q.trim())
  if (filter.type) params.set('type', filter.type)
  if (filter.mode) params.set('mode', filter.mode)
  if (filter.open) params.set('open', '1')
  if (filter.rerun) params.set('rerun', '1')
  if (filter.changed) params.set('changed', '1')
  if (/^\d+$/.test(filter.commander.trim())) params.set('commander', filter.commander.trim())
  params.set('offset', String(filter.offset))
  params.set('limit', String(limit))
  return params.toString()
}

// "1000141 168" lines: an activity and optionally its hours after the period
export function parseActs(text: string): { ids: number[]; hours: Record<string, number> } | string {
  const ids: number[] = []
  const hours: Record<string, number> = {}
  for (const line of text.split(/\r?\n/)) {
    const parts = line.split(/[\s,;]+/).filter(Boolean)
    if (!parts.length) continue
    if (parts.length > 2 || !parts.every((p) => /^-?\d+$/.test(p))) return `看不懂这一行：“${line.trim()}”（写成 活动id 或 活动id 小时数）`
    const id = Number(parts[0])
    if (id <= 0) return `活动 id 要大于 0：“${line.trim()}”`
    ids.push(id)
    if (parts.length === 2) hours[String(id)] = Number(parts[1])
  }
  return { ids, hours }
}
