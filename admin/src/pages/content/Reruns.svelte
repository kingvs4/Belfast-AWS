<script lang="ts">
  // Capsule Rerun management: the packages (what each runs, taking one out
  // and putting it back) and what one commander picked. The client is a fixed
  // build: it has packages 1-9 and its own copy of the periods, so only those
  // can be managed, and the periods are shown, not edited.
  import Page from '../../components/Page.svelte'
  import Panel from '../../components/Panel.svelte'
  import Modal from '../../components/Modal.svelte'
  import ContentTabs from '../../components/ContentTabs.svelte'
  import { createQuery } from '@tanstack/svelte-query'
  import { api } from '../../lib/api'
  import { createWrite, get } from '../../lib/query'
  import { contentKeys } from '../../lib/content'
  import { param } from '../../lib/router.svelte'
  import { stamp } from '../../lib/format'
  import { gmKeys, modeLabels, parseActs, type CommanderRerun, type RerunChange, type RerunConfig, type RerunPackage } from '../../lib/gm'

  const config = createQuery(() => ({ queryKey: gmKeys.remasters, queryFn: get<RerunConfig>('/remasters') }))
  const data = $derived(config.data ?? null)
  const running = $derived((data?.packages ?? []).filter((p) => !p.removed))
  const removed = $derived((data?.packages ?? []).filter((p) => p.removed))

  // --- packages
  let editing = $state<RerunPackage | null>(null)
  let name = $state('')
  let acts = $state('')
  let problem = $state('')
  let dialog = $state<Modal>()

  function edit(pkg: RerunPackage) {
    editing = pkg
    name = pkg.name
    acts = pkg.acts.map((a) => `${a.id} ${a.hours}`).join('\n')
    problem = ''
    dialog?.show()
  }

  const saving = createWrite(
    ({ id, body }: { id: number; body: object }) => api('POST', `/remasters/${id}/edit`, body),
    [gmKeys.remasters, gmKeys.all, contentKeys.events],
    { success: '复刻包已保存，服务端已生效，不用重启', onSuccess: () => dialog?.close() },
  )

  function save() {
    if (!editing) return
    const parsed = parseActs(acts)
    if (typeof parsed === 'string') {
      problem = parsed
      return
    }
    problem = ''
    saving.mutate({ id: editing.id, body: { name: name.trim(), act_ids: parsed.ids, hours: parsed.hours } })
  }

  const removal = createWrite(
    ({ id, force }: { id: number; force: boolean }) => api('POST', `/remasters/${id}/remove`, { force }),
    [gmKeys.remasters, gmKeys.all, contentKeys.events],
    { success: '复刻包已移除（留着原行，可以“恢复”），服务端已生效' },
  )

  function remove(pkg: RerunPackage) {
    const tail = pkg.picks_now ? `\n\n当前复刻期有 ${pkg.picks_now} 个玩家选了它，移除后他们下次登录会失去它的活动。` : ''
    if (!confirm(`移除复刻包 ${pkg.id}「${pkg.name || '特殊包'}」？${tail}`)) return
    removal.mutate({ id: pkg.id, force: pkg.picks_now > 0 })
  }

  const restoring = createWrite((id: number) => api('POST', '/remasters/add', { id }), [gmKeys.remasters, gmKeys.all, contentKeys.events], { success: '复刻包已恢复，服务端已生效' })

  // --- one commander
  let who = $state(param('commander') ? String(param('commander')) : '')
  let loaded = $state(param('commander') ?? 0)
  const player = createQuery(() => ({ queryKey: gmKeys.commander(loaded), queryFn: get<CommanderRerun>(`/commanders/${loaded}/remasters`), enabled: loaded > 0, retry: false }))
  const view = $derived(player.data ?? null)

  function load() {
    loaded = /^\d+$/.test(who.trim()) ? Number(who.trim()) : 0
  }

  const commanderWrite = createWrite(
    ({ path, body }: { path: string; body?: object }) => api<RerunChange>('POST', `/commanders/${loaded}/remasters/${path}`, body),
    [gmKeys.remasters],
    {
      success: (answer, { path }) =>
        `${path === 'reset' ? `已放弃复刻包 ${answer.change.remaster_id}` : `已清空 ${answer.change.removed} 条复刻历史`}${answer.change.online ? '，在线客户端已收到复刻状态推送（SC_11213）' : ''}`,
    },
  )

  function abandon() {
    const pick = view?.current
    if (!pick) return
    if (!confirm(`放弃玩家 ${loaded} 当前复刻期选的包 ${pick.remaster_id}「${pick.name}」？\n\n只删这一条选择，其他历史保留，不踢人；活动里已有的进度和领奖记录不动。重新选同一个包会让它的活动从头开始。`)) return
    commanderWrite.mutate({ path: 'reset' }, { onSuccess: () => player.refetch() })
  }

  function clearAll() {
    if (!view?.picks.length) return
    if (!confirm(`清空玩家 ${loaded} 的全部 ${view.picks.length} 条复刻历史？\n\n这会让他所有包都能重新选，不能撤销。`)) return
    if (prompt('再确认一次：输入 clear-all') !== 'clear-all') return
    commanderWrite.mutate({ path: 'clear', body: { confirm: 'clear-all' } }, { onSuccess: () => player.refetch() })
  }
</script>

<Page title="Reruns" sub="CAPSULE RERUN" back="/">
  <div class="relative flex items-start gap-6 pt-[18px] pr-10 pb-7 pl-16">
    <ContentTabs />
    <div class="flex min-w-0 flex-1 flex-wrap items-start gap-6">
      <div class="flex min-w-0 flex-[1_1_640px] flex-col gap-5">
        <section class="ip-panel px-5 py-4 text-[15px] leading-relaxed text-[#e5edff]" aria-label="说明">
          <p class="m-0"><b>复刻包</b>：保存在 <code>activity_re.json</code>，改完服务端立即采用（不用重启）。客户端是固定版本，只有 <b>1–{data?.client_packages ?? 9} 号包</b>，包的名字、入口和“复刻期”按钮都来自客户端自己的配置：</p>
          <ul class="m-0 mt-1 pl-5 text-soft">
            <li>可以管理包里的活动、移除/恢复这些包；新包号客户端没有入口，所以不能新增第 10 号包。</li>
            <li>复刻期（下面的时间窗）只读：客户端按自己那份时间窗决定按钮，只改服务端会对不上。</li>
            <li>改动对已在线玩家：下次登录生效（登录时服务端重新下发活动和复刻状态）。</li>
          </ul>
        </section>

        <Panel title="复刻期" sub="PERIODS">
          {#snippet actions()}{#if data}<span class="text-sm text-soft">{data.enabled ? (data.open_timer ? `现在是第 ${data.open_timer} 期` : '现在不在复刻期') : '这个地区没有复刻'}</span>{/if}{/snippet}
          <div class="flex flex-col px-5 py-2">
            {#each data?.timers ?? [] as timer (timer.id)}
              <div class="flex items-center gap-4 border-b border-white/10 py-2 last:border-0">
                <span class="num w-8 text-xl">{timer.id}</span>
                <span class="num text-lg">{stamp(timer.start)} → {stamp(timer.end)}</span>
                {#if timer.open}<span class="ip-tag bg-[#2f9e5c] text-white">进行中</span>{/if}
              </div>
            {/each}
          </div>
        </Panel>

        <Panel title="复刻包" sub="PACKAGES">
          <div class="flex flex-col gap-2.5 p-3">
            {#each running as pkg (pkg.id)}
              <article class="ip-row flex flex-col gap-2 px-5 py-3">
                <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                  <span class="num text-2xl">{pkg.id}</span>
                  <h3 class="m-0 text-xl">{pkg.name || '（特殊包，无名字）'}</h3>
                  {#if pkg.special}<span class="ip-tag bg-[#8a5cd0] text-white">特殊（可重复选）</span>{/if}
                  <span class="ip-sub">活动 <span class="num text-base tracking-normal text-white">{pkg.acts.length}</span></span>
                  <span class="ip-sub">选过 <span class="num text-base tracking-normal text-white">{pkg.picks}</span></span>
                  <span class="ip-sub">本期 <span class="num text-base tracking-normal text-white">{pkg.picks_now}</span></span>
                  <span class="ml-auto flex gap-2.5">
                    <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" onclick={() => edit(pkg)}>编辑活动</button>
                    <button type="button" class="ip-danger h-10 px-[18px] text-[17px]" disabled={removal.isPending || running.length <= 1} title={running.length <= 1 ? '复刻至少要留一个包' : ''} onclick={() => remove(pkg)}>移除</button>
                  </span>
                </div>
                <div class="flex flex-wrap gap-1.5">
                  {#each pkg.acts as act (act.id)}
                    <span class={['ip-tag', act.known ? 'bg-white/10 text-white' : 'bg-red text-white']} title={`${act.name || ''}｜type ${act.type}｜${modeLabels[act.mode] ?? ''}｜期末后 ${act.hours} 小时结束${act.open ? '｜全局已开着' : ''}`}>
                      <span class="num">{act.id}</span> {act.name}{act.hours ? ` +${act.hours}h` : ''}{act.open ? ' ●' : ''}
                    </span>
                  {/each}
                </div>
              </article>
            {:else}
              {#if config.isSuccess}<p class="m-0 px-2 py-6 text-center text-soft">{data?.enabled ? '没有复刻包' : '这个地区没有复刻'}</p>{/if}
            {/each}
            {#if config.error}<p class="m-0 px-2 py-6 text-center text-bad">{config.error.message}</p>{/if}
          </div>
        </Panel>

        {#if removed.length}
          <Panel title="已移除的包" sub="PUT BACK">
            <div class="flex flex-col gap-2.5 p-3">
              {#each removed as pkg (pkg.id)}
                <article class="ip-row flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-3">
                  <span class="num text-2xl">{pkg.id}</span>
                  <h3 class="m-0 text-xl">{pkg.name || '（特殊包）'}</h3>
                  <span class="ip-sub">活动 <span class="num text-base tracking-normal text-white">{pkg.acts.length}</span></span>
                  <button type="button" class="ip-btn ml-auto h-10 px-[18px] text-[17px]" disabled={restoring.isPending} onclick={() => restoring.mutate(pkg.id)}>恢复</button>
                </article>
              {/each}
            </div>
          </Panel>
        {/if}
      </div>

      <div class="flex min-w-[340px] flex-[0_1_460px] flex-col gap-5">
        <Panel title="玩家复刻" sub="PLAYER">
          <div class="flex flex-col gap-3 px-5 py-4">
            <div class="flex items-end gap-3">
              <label class="ip-lab flex-1">commander id
                <input class="ip-field" inputmode="numeric" bind:value={who} onkeydown={(e) => e.key === 'Enter' && load()} />
              </label>
              <button type="button" class="ip-btn h-10 px-[18px] text-[17px]" onclick={load}>查询</button>
            </div>
            {#if player.error}<p class="m-0 text-bad">{player.error.message}</p>{/if}
            {#if view}
              <p class="m-0 text-[15px] text-soft">
                {#if !view.enabled}这个地区没有复刻。{:else if view.timer}现在是第 {view.open_timer} 期（{stamp(view.timer.start)} → {stamp(view.timer.end)}）。{:else}现在不在复刻期。{/if}
              </p>
              {#if view.current}
                <div class="ip-row flex flex-col gap-1 px-4 py-3">
                  <span class="ip-sub">当前复刻（本期选的）</span>
                  <span class="text-xl"><span class="num">{view.current.remaster_id}</span> {view.current.name || '（特殊包）'}</span>
                  <span class="text-sm text-soft">选于 {stamp(view.current.activated_at)}{view.current.known ? '' : '｜这个包已不在表里'}</span>
                </div>
              {:else if view.enabled}
                <p class="m-0 text-[15px]">这个玩家本期没有选复刻。</p>
              {/if}
              <button type="button" class="ip-danger h-10 px-[18px] text-[17px]" disabled={!view.current || commanderWrite.isPending} onclick={abandon}>放弃当前复刻</button>
              <p class="m-0 text-[13px] leading-snug text-soft">只删本期这一条，其他历史保留，不踢人。在线玩家会收到复刻状态推送（SC_11213），主界面的复刻按钮回来；但客户端内存里“这个包已选过”的标记要<b>重新登录</b>才清，所以要重选同一个包请让他重登（选别的包不用）。活动里已有的进度不动，重新选同一个包会让它的活动从头开始。</p>

              <div class="ip-strip">历史（{view.picks.length}）</div>
              <div class="flex flex-col gap-1.5">
                {#each [...view.picks].reverse() as pick (pick.remaster_id)}
                  <div class="ip-row flex flex-col gap-0.5 px-4 py-2">
                    <span class="flex flex-wrap items-baseline gap-2">
                      <span class="num text-lg">{pick.remaster_id}</span> {pick.name || '（特殊包）'}
                      <span class="ip-sub">第 {pick.timer_id} 期</span>
                      {#if pick.current}<span class="ip-tag bg-[#2f9e5c] text-white">本期</span>{/if}
                      {#if pick.latest}<span class="ip-tag bg-[#3d7ff0] text-white" title="它的活动就是这个玩家现在在跑的">最近一次</span>{/if}
                      {#if !pick.known}<span class="ip-tag bg-red text-white">包已移除</span>{/if}
                    </span>
                    <span class="text-sm text-soft">{stamp(pick.activated_at)}</span>
                    {#if pick.latest && pick.acts?.length}
                      <span class="text-sm text-soft">活动：{pick.acts.filter((a) => a.running).length} 个还在跑，{pick.acts.filter((a) => !a.running).length} 个已结束</span>
                    {/if}
                  </div>
                {:else}
                  <p class="m-0 text-soft">没有复刻历史</p>
                {/each}
              </div>

              <div class="ip-danger-zone mt-2 flex flex-col gap-2 p-3">
                <span class="ip-sub">危险操作</span>
                <button type="button" class="ip-danger h-10 px-[18px] text-[17px]" disabled={!view.picks.length || commanderWrite.isPending} onclick={clearAll}>清空全部复刻历史</button>
                <span class="text-[13px] text-soft">删除这个玩家所有的复刻选择（每个包都能重新选），要输入 clear-all 再确认一次；和上面的“放弃当前复刻”是两件事。</span>
              </div>
            {/if}
          </div>
        </Panel>
      </div>
    </div>
  </div>
</Page>

<Modal bind:this={dialog} title={editing ? `编辑复刻包 ${editing.id}` : '编辑复刻包'} width="w-[min(620px,94vw)]">
  <div class="flex flex-col gap-3">
    <label class="ip-lab">名字
      <input class="ip-field" bind:value={name} maxlength="60" />
    </label>
    <label class="ip-lab">包里的活动（每行一个：活动id [期末后多少小时结束]）
      <textarea class="ip-field min-h-[240px] font-mono" bind:value={acts} spellcheck="false"></textarea>
    </label>
    <p class="m-0 text-[13px] text-soft">小时数是活动在复刻期结束后再留多久（商店/PT 活动常写 168，不写就是 0）。活动 id 必须在 activity_template 里；保存前服务端会按启动时的读法检查，不通过就原样保留。</p>
    {#if problem}<p class="m-0 text-bad">{problem}</p>{/if}
    <div class="flex justify-end gap-3">
      <button type="button" class="ip-btn2 h-10 px-[18px] text-[17px]" onclick={() => dialog?.close()}>取消</button>
      <button type="button" class="ip-btn h-10 px-[18px] text-[17px]" disabled={saving.isPending} onclick={save}>保存并生效</button>
    </div>
  </div>
</Modal>
