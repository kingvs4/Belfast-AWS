<script lang="ts">
  // Global activity management: which activities run for everybody. A switch
  // is saved in activity_template.json and the running server uses it at
  // once; the commander's own activities are on their Activities screen.
  import Page from '../../components/Page.svelte'
  import Panel from '../../components/Panel.svelte'
  import Seg from '../../components/Seg.svelte'
  import ContentTabs from '../../components/ContentTabs.svelte'
  import { createQuery } from '@tanstack/svelte-query'
  import { api } from '../../lib/api'
  import { createWrite, get } from '../../lib/query'
  import { contentKeys } from '../../lib/content'
  import { stamp, count } from '../../lib/format'
  import { gmKeys, listQuery, modeLabels, type ActivityFilter, type ActivityMode, type GlobalActivities, type GlobalActivity, type ReloadResult } from '../../lib/gm'

  const pageSize = 100

  let search = $state('')
  let query = $state('')
  let type = $state('')
  let mode = $state<'' | ActivityMode>('')
  let openOnly = $state(false)
  let rerunOnly = $state(false)
  let changedOnly = $state(false)
  let commander = $state('')
  let offset = $state(0)

  // the search waits for a pause in the typing
  $effect(() => {
    const text = search
    const timer = setTimeout(() => {
      if (text !== query) {
        query = text
        offset = 0
      }
    }, 300)
    return () => clearTimeout(timer)
  })

  const filter = $derived<ActivityFilter>({ q: query, type, mode, open: openOnly, rerun: rerunOnly, changed: changedOnly, commander, offset })
  const list = createQuery(() => ({
    queryKey: gmKeys.list(filter),
    queryFn: get<GlobalActivities>(`/activities?${listQuery(filter, pageSize)}`),
    placeholderData: (previous) => previous,
  }))
  const data = $derived(list.data ?? null)
  const pages = $derived(Math.max(1, Math.ceil((data?.total ?? 0) / pageSize)))
  const page = $derived(Math.floor(offset / pageSize) + 1)

  const modes: { value: '' | ActivityMode; label: string }[] = [
    { value: '', label: '全部' },
    { value: 'always', label: '常开' },
    { value: 'stop', label: '关闭' },
    { value: 'timer', label: '定时' },
    { value: 'newuser', label: '新玩家' },
  ]
  const tagColors: Record<ActivityMode, string> = {
    always: 'bg-[#2f9e5c] text-white',
    stop: 'bg-white/15 text-soft',
    timer: 'bg-[#3d7ff0] text-white',
    newuser: 'bg-[#8a5cd0] text-white',
    other: 'bg-white/10 text-soft',
  }
  const verbs = { open: '开启', close: '关闭', restore: '恢复原规则' }

  const change = createWrite(
    ({ id, op }: { id: number; op: 'open' | 'close' | 'restore' }) => api<{ activity: GlobalActivity; changed: boolean }>('POST', `/activities/${id}/${op}`),
    [gmKeys.all, contentKeys.events],
    { success: (answer, { id, op }) => (answer.changed ? `活动 ${id} 已${verbs[op]}，服务端已生效，不用重启` : `活动 ${id} 没有变化`) },
  )

  function run(row: GlobalActivity, op: 'open' | 'close' | 'restore') {
    if (op === 'open') {
      const warnings = [row.note, row.mode === 'timer' ? '它原来是定时规则，开启会改成常开（随时可“恢复原规则”）。' : '', row.reruns.length ? `它也在复刻包 ${row.reruns.join('、')} 里。` : ''].filter(Boolean)
      if (warnings.length && !confirm(`开启活动 ${row.id}「${row.name}」？\n\n${warnings.join('\n')}`)) return
    }
    change.mutate({ id: row.id, op })
  }

  const reload = createWrite(() => api<ReloadResult>('POST', '/activities/reload'), [gmKeys.all, contentKeys.events], {
    success: (r) => `已从文件重载：${r.activities} 个活动、${r.packages} 个复刻包；有改动的活动 ${r.changed_windows} 个、复刻包 ${r.changed_packages} 个`,
  })

  function reset() {
    search = query = type = commander = ''
    mode = ''
    openOnly = rerunOnly = changedOnly = false
    offset = 0
  }

  function when(row: GlobalActivity): string {
    if (row.mode === 'timer') return `${stamp(row.start)} → ${stamp(row.end)}`
    return row.time || '（没有 time 字段）'
  }
  function original(row: GlobalActivity): string {
    if (row.original_mode === 'timer') {
      const parts = row.original.match(/\d+/g)?.map(Number) ?? []
      if (parts.length >= 12) return `timer ${parts[0]}-${parts[1]}-${parts[2]} ${parts[3]}:${String(parts[4]).padStart(2, '0')} → ${parts[6]}-${parts[7]}-${parts[8]} ${parts[9]}:${String(parts[10]).padStart(2, '0')}`
    }
    return row.original || '（原本没有 time 字段）'
  }
</script>

<Page title="Activities" sub="GLOBAL SWITCHES" back="/">
  {#snippet actions()}
    {#if data}<span class="text-soft">已发布 <span class="num text-xl text-white">#{data.generation}</span></span>{/if}
    <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" disabled={reload.isPending} onclick={() => reload.mutate()} title="重新读取 activity_template / activity_re / activity_re_timer 并让服务端立即采用；读不出来时保持原配置">从文件重载</button>
  {/snippet}
  <div class="relative flex items-start gap-6 pt-[18px] pr-10 pb-7 pl-16">
    <ContentTabs />
    <div class="flex min-w-0 flex-1 flex-col gap-5">
      <section class="ip-panel px-5 py-4 text-[15px] leading-relaxed text-[#e5edff]" aria-label="说明">
        <p class="m-0"><b>全局开关</b>：这里改的是全服的活动时段（保存在 <code>activity_template.json</code>，重启后仍然有效，服务端不用重启）。“开启”= 常开，“关闭”= stop，“恢复原规则”= 还原后台改动前的时间规则。</p>
        <p class="m-0 mt-1.5 text-soft">开关只决定活动是否上线，<b>不补玩法实现</b>：51401（建造池）开着会让建造页按钮失效，51406 开着登录会弹“缺少任务配置 id:23888”，51407 开着也不显示内容。复刻、永久活动、新玩家窗口会让某个玩家看到全局 stop 的活动，请用右侧“玩家视角”核对。已在线的玩家需要<b>重新登录</b>才能看到入口变化。</p>
      </section>

      <Panel title="活动列表" sub="ACTIVITY TEMPLATE" class="min-w-0">
        {#snippet actions()}
          {#if data}
            <span class="flex gap-4 text-sm text-soft">
              <span>共 <span class="num text-lg text-white">{count(data.all)}</span></span>
              <span>现在开着 <span class="num text-lg text-white">{count(data.open_now)}</span></span>
              <span>后台改过 <span class="num text-lg text-white">{count(data.changed)}</span></span>
            </span>
          {/if}
        {/snippet}
        <div class="flex flex-wrap items-end gap-x-4 gap-y-3 px-5 py-4">
          <label class="ip-lab min-w-[220px] flex-1">搜索（id、名称、type）
            <input class="ip-field" placeholder="例如 1000141 或 Helena" bind:value={search} />
          </label>
          <label class="ip-lab w-[150px]">type
            <select class="ip-field" bind:value={type} onchange={() => (offset = 0)}>
              <option value="">全部</option>
              {#each data?.types ?? [] as t (t.type)}<option value={String(t.type)}>{t.type}（{t.count}）</option>{/each}
            </select>
          </label>
          <label class="ip-lab w-[150px]">玩家视角 commander id
            <input class="ip-field" inputmode="numeric" placeholder="可不填" bind:value={commander} onchange={() => (offset = 0)} />
          </label>
          <Seg options={modes} bind:value={mode} label="时间规则" onchange={() => (offset = 0)} />
          <label class="flex items-center gap-2 text-[15px]"><input type="checkbox" bind:checked={openOnly} onchange={() => (offset = 0)} /> 只看现在开着的</label>
          <label class="flex items-center gap-2 text-[15px]"><input type="checkbox" bind:checked={rerunOnly} onchange={() => (offset = 0)} /> 只看复刻包里的</label>
          <label class="flex items-center gap-2 text-[15px]"><input type="checkbox" bind:checked={changedOnly} onchange={() => (offset = 0)} /> 只看后台改过的</label>
          <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" onclick={reset}>清除筛选</button>
        </div>

        <div class="flex flex-col gap-2.5 px-3 pb-3">
          {#each data?.items ?? [] as row (row.id)}
            <article class={['ip-row flex flex-col gap-1.5 px-5 py-3', row.overridden && 'ip-sel']}>
              <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                <span class="num text-2xl">{row.id}</span>
                <h3 class="m-0 min-w-0 truncate text-xl">{row.name || '（无名）'}</h3>
                <span class="ip-sub">TYPE <span class="num text-base tracking-normal text-white">{row.type}</span></span>
                {#if row.mark}<span class="ip-sub">MARK <span class="num text-base tracking-normal text-white">{row.mark}</span></span>{/if}
                <span class={['ip-tag', tagColors[row.mode]]}>{modeLabels[row.mode]}</span>
                {#if row.open}<span class="ip-tag bg-[#2f9e5c] text-white">现在开着</span>{:else}<span class="ip-tag bg-white/10 text-soft">现在关着</span>{/if}
                {#if row.type_open}<span class="ip-tag bg-white/10 text-soft" title="这个 type 不看时间规则，一直在列表里">type 常驻</span>{/if}
                {#if row.overridden}<span class="ip-tag bg-warn text-[#3a2a08]">后台改过</span>{/if}
                {#if row.player}
                  <span class={['ip-tag', row.player.running ? 'bg-[#3d7ff0] text-white' : 'bg-white/10 text-soft']} title={row.player.source === 'own' ? '由复刻/永久活动/新玩家窗口给这个玩家开着' : '全局规则'}>
                    玩家 {commander}：{row.player.running ? (row.player.source === 'own' ? '专属开着' : '开着') : '看不到'}
                  </span>
                {/if}
              </div>
              <div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-[15px] text-[#e5edff]">
                <span>当前规则 <span class="num">{when(row)}</span></span>
                {#if row.overridden}<span class="text-soft">原规则 <span class="num">{original(row)}</span></span>{/if}
                {#if row.reruns.length}<span class="text-soft">复刻包 {#each row.reruns as id (id)}<span class="ip-tag bg-white/10 text-white">{id}</span>{/each}</span>{/if}
              </div>
              {#if row.note}<p class="m-0 text-[14px] text-warn">⚠ {row.note}</p>{/if}
              <div class="flex gap-2.5">
                <button type="button" class="ip-btn h-10 px-[18px] text-[17px]" disabled={change.isPending || row.mode === 'always' || row.mode === 'newuser'} title={row.mode === 'newuser' ? '新玩家专属窗口不能全局常开' : ''} onclick={() => run(row, 'open')}>开启</button>
                <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" disabled={change.isPending || row.mode === 'stop'} onclick={() => run(row, 'close')}>关闭</button>
                <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" disabled={change.isPending || !row.overridden} onclick={() => run(row, 'restore')}>恢复原规则</button>
              </div>
            </article>
          {:else}
            {#if list.isSuccess}<p class="m-0 px-2 py-6 text-center text-soft">没有符合条件的活动</p>{/if}
          {/each}
          {#if list.error}<p class="m-0 px-2 py-6 text-center text-bad">{list.error.message}</p>{/if}
        </div>

        {#if data && data.total > pageSize}
          <div class="flex items-center justify-center gap-4 px-5 pb-4">
            <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" disabled={page <= 1} onclick={() => (offset = Math.max(0, offset - pageSize))}>上一页</button>
            <span class="num text-lg">{page} / {pages}（{count(data.total)} 条）</span>
            <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" disabled={page >= pages} onclick={() => (offset += pageSize)}>下一页</button>
          </div>
        {/if}
      </Panel>
    </div>
  </div>
</Page>
