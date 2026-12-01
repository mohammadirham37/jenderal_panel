<script lang="ts">
	import { onDestroy, onMount } from 'svelte';
	import { api } from '#lib/api.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	interface Process {
		pid: number;
		user: string;
		cpu: number;
		ram: number;
		command: string;
	}

	type SortKey = 'pid' | 'user' | 'cpu' | 'ram' | 'command';

	const t = (key: string) => translate($language, key);

	let processes = $state<Process[]>([]);
	let loading = $state(true);
	let refreshing = $state(false);
	let error = $state('');
	let updatedAt = $state<Date | null>(null);

	// Table controls
	let query = $state('');
	let userFilter = $state('all');
	let sortKey = $state<SortKey>('cpu');
	let sortDesc = $state(true);
	let pageSize = $state(50);
	let expandedPid = $state<number | null>(null);

	// Auto refresh
	let autoRefresh = $state(false);
	let intervalSec = $state(5);
	let timer: ReturnType<typeof setInterval> | null = null;

	// Kill dialog
	let killTarget = $state<Process | null>(null);
	let killSignal = $state('TERM');
	let killing = $state(false);

	const users = $derived.by(() => {
		const counts = new Map<string, number>();
		for (const p of processes) counts.set(p.user, (counts.get(p.user) ?? 0) + 1);
		return [...counts.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
	});

	const filtered = $derived.by(() => {
		const q = query.trim().toLowerCase();
		const list = processes.filter((p) => {
			if (userFilter !== 'all' && p.user !== userFilter) return false;
			if (!q) return true;
			return String(p.pid) === q || p.command.toLowerCase().includes(q) || p.user.toLowerCase().includes(q);
		});
		const dir = sortDesc ? -1 : 1;
		return list.sort((a, b) => {
			let c = 0;
			if (sortKey === 'user' || sortKey === 'command') c = a[sortKey].localeCompare(b[sortKey]);
			else c = a[sortKey] - b[sortKey];
			return c * dir || a.pid - b.pid;
		});
	});
	const shown = $derived(filtered.slice(0, pageSize));

	const totals = $derived({
		count: processes.length,
		cpu: processes.reduce((sum, p) => sum + p.cpu, 0),
		ram: processes.reduce((sum, p) => sum + p.ram, 0),
		users: users.length
	});
	const topCPU = $derived(processes.reduce<Process | null>((top, p) => (!top || p.cpu > top.cpu ? p : top), null));
	const topRAM = $derived(processes.reduce<Process | null>((top, p) => (!top || p.ram > top.ram ? p : top), null));

	async function loadProcesses() {
		refreshing = true;
		try {
			processes = (await api.get<Process[] | null>('/api/v1/processes')) ?? [];
			error = '';
			updatedAt = new Date();
		} catch (err) {
			error = err instanceof Error ? err.message : t('prc.loadFailed');
		} finally {
			loading = false;
			refreshing = false;
		}
	}

	function restartTimer() {
		if (timer) clearInterval(timer);
		timer = autoRefresh ? setInterval(loadProcesses, intervalSec * 1000) : null;
	}

	function toggleAutoRefresh() {
		autoRefresh = !autoRefresh;
		restartTimer();
	}

	function sortBy(key: SortKey) {
		if (sortKey === key) sortDesc = !sortDesc;
		else {
			sortKey = key;
			// Numbers read best largest-first, text A→Z.
			sortDesc = key === 'cpu' || key === 'ram';
		}
	}

	function openKill(p: Process) {
		killTarget = p;
		killSignal = 'TERM';
	}

	async function killProcess() {
		if (!killTarget) return;
		const proc = killTarget;
		const signal = killSignal;
		killing = true;
		try {
			await api.post(`/api/v1/processes/${proc.pid}/kill`, { signal });
			toast.success(t('prc.toast.signalSent').replace('{signal}', signal).replace('{pid}', String(proc.pid)));
			killTarget = null;
			await loadProcesses();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : t('prc.toast.killFailed').replace('{pid}', String(proc.pid)));
		} finally {
			killing = false;
		}
	}

	function level(value: number) {
		if (value >= 50) return { text: 'text-red-300', bar: 'bg-red-500' };
		if (value >= 20) return { text: 'text-yellow-300', bar: 'bg-yellow-500' };
		return { text: 'text-gray-300', bar: 'bg-blue-500' };
	}

	function onKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape' && killTarget && !killing) killTarget = null;
	}

	onMount(loadProcesses);
	onDestroy(() => {
		if (timer) clearInterval(timer);
	});

	const columns: { key: SortKey; label: string; align?: string }[] = [
		{ key: 'pid', label: 'PID' },
		{ key: 'user', label: 'prc.table.user' },
		{ key: 'cpu', label: 'CPU %' },
		{ key: 'ram', label: 'RAM %' },
		{ key: 'command', label: 'prc.table.command' }
	];
	const controlClass =
		'rounded-lg border border-gray-600 bg-gray-900 px-3 py-2 text-sm text-gray-200 focus:border-blue-500 focus:outline-none';
</script>

<svelte:window onkeydown={onKeydown} />

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div>
			<h2 class="text-2xl font-bold text-white">{t('prc.title')}</h2>
			<p class="mt-1 text-sm text-gray-400">{t('prc.subtitle')}</p>
		</div>
		<div class="flex flex-wrap items-center gap-2">
			<div class="flex items-center overflow-hidden rounded-lg border border-gray-600">
				<button
					type="button"
					onclick={toggleAutoRefresh}
					aria-pressed={autoRefresh}
					class="flex cursor-pointer items-center gap-2 px-3 py-2 text-sm transition-colors {autoRefresh
						? 'bg-green-600/20 text-green-300'
						: 'bg-gray-800 text-gray-300 hover:bg-gray-700'}"
				>
					<span class="h-2 w-2 rounded-full {autoRefresh ? 'animate-pulse bg-green-400' : 'bg-gray-500'}"></span>
					{t('prc.auto')}
				</button>
				<select
					bind:value={intervalSec}
					onchange={restartTimer}
					aria-label={t('prc.interval')}
					class="cursor-pointer border-l border-gray-600 bg-gray-800 px-2 py-2 text-sm text-gray-300 focus:outline-none"
				>
					{#each [2, 5, 10, 30] as s (s)}
						<option value={s}>{s}s</option>
					{/each}
				</select>
			</div>
			<button
				type="button"
				onclick={loadProcesses}
				disabled={refreshing}
				class="flex cursor-pointer items-center gap-2 rounded-lg bg-gray-700 px-3 py-2 text-sm text-gray-200 transition-colors hover:bg-gray-600 disabled:opacity-60"
			>
				<svg class="h-4 w-4 {refreshing ? 'animate-spin' : ''}" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
					<path fill-rule="evenodd" d="M15.31 4.69a.75.75 0 0 1 .75.75v3.5a.75.75 0 0 1-.75.75h-3.5a.75.75 0 0 1 0-1.5h1.7A5.5 5.5 0 0 0 4.5 10a.75.75 0 0 1-1.5 0 7 7 0 0 1 11.56-5.31V5.44a.75.75 0 0 1 .75-.75ZM16.25 9.25a.75.75 0 0 1 .75.75 7 7 0 0 1-11.56 5.31v.25a.75.75 0 0 1-1.5 0v-3.5a.75.75 0 0 1 .75-.75h3.5a.75.75 0 0 1 0 1.5h-1.7A5.5 5.5 0 0 0 15.5 10a.75.75 0 0 1 .75-.75Z" clip-rule="evenodd" />
				</svg>
				{t('prc.refresh')}
			</button>
		</div>
	</div>

	{#if loading}
		<div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
			{#each Array(4) as _}
				<div class="h-20 animate-pulse rounded-xl bg-gray-800"></div>
			{/each}
		</div>
		<div class="h-64 animate-pulse rounded-xl bg-gray-800"></div>
	{:else if error && processes.length === 0}
		<div class="rounded-lg border border-red-700 bg-red-900/40 p-4 text-red-300">{error}</div>
	{:else}
		<!-- Summary -->
		<div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
			<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
				<div class="text-xs uppercase tracking-wider text-gray-400">{t('prc.stat.processes')}</div>
				<div class="mt-1 text-2xl font-semibold text-white">{totals.count}</div>
				<div class="mt-1 text-xs text-gray-500">{t('prc.stat.users').replace('{n}', String(totals.users))}</div>
			</div>
			<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
				<div class="text-xs uppercase tracking-wider text-gray-400">{t('prc.stat.cpu')}</div>
				<div class="mt-1 text-2xl font-semibold {level(totals.cpu).text}">{totals.cpu.toFixed(1)}%</div>
				<div class="mt-1 text-xs text-gray-500">{t('prc.stat.cpuHint')}</div>
			</div>
			<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
				<div class="text-xs uppercase tracking-wider text-gray-400">{t('prc.stat.ram')}</div>
				<div class="mt-1 text-2xl font-semibold {level(totals.ram).text}">{totals.ram.toFixed(1)}%</div>
				<div class="mt-2 h-1.5 overflow-hidden rounded-full bg-gray-700">
					<div class="h-full rounded-full {level(totals.ram).bar}" style="width: {Math.min(100, totals.ram)}%"></div>
				</div>
			</div>
			<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
				<div class="text-xs uppercase tracking-wider text-gray-400">{t('prc.stat.top')}</div>
				{#if topCPU}
					<div class="mt-1 truncate font-mono text-xs text-gray-200" title={topCPU.command}>
						<span class="text-gray-500">CPU</span> {topCPU.cpu.toFixed(1)}% · {topCPU.command}
					</div>
				{/if}
				{#if topRAM}
					<div class="mt-1 truncate font-mono text-xs text-gray-200" title={topRAM.command}>
						<span class="text-gray-500">RAM</span> {topRAM.ram.toFixed(1)}% · {topRAM.command}
					</div>
				{/if}
			</div>
		</div>

		{#if error}
			<div class="rounded-lg border border-yellow-700 bg-yellow-900/30 p-3 text-sm text-yellow-200">{error}</div>
		{/if}

		<div class="rounded-xl border border-gray-700 bg-gray-800">
			<!-- Toolbar -->
			<div class="flex flex-wrap items-center gap-2 border-b border-gray-700 p-3">
				<input
					type="search"
					bind:value={query}
					placeholder={t('prc.search')}
					aria-label={t('prc.search')}
					class="min-w-56 flex-1 {controlClass} placeholder:text-gray-500"
				/>
				<select bind:value={userFilter} aria-label={t('prc.table.user')} class="cursor-pointer {controlClass}">
					<option value="all">{t('prc.allUsers')} ({processes.length})</option>
					{#each users as [user, count] (user)}
						<option value={user}>{user} ({count})</option>
					{/each}
				</select>
				<select bind:value={pageSize} aria-label={t('prc.rows')} class="cursor-pointer {controlClass}">
					{#each [25, 50, 100, 500] as n (n)}
						<option value={n}>{t('prc.rowsN').replace('{n}', String(n))}</option>
					{/each}
				</select>
			</div>

			<div class="overflow-x-auto">
				<table class="w-full text-sm">
					<thead>
						<tr class="border-b border-gray-700 text-left">
							{#each columns as col (col.key)}
								<th class="px-4 py-2.5 font-medium" aria-sort={sortKey === col.key ? (sortDesc ? 'descending' : 'ascending') : 'none'}>
									<button
										type="button"
										onclick={() => sortBy(col.key)}
										class="flex cursor-pointer items-center gap-1 text-xs uppercase tracking-wider {sortKey === col.key
											? 'text-white'
											: 'text-gray-400 hover:text-gray-200'}"
									>
										{col.label.startsWith('prc.') ? t(col.label) : col.label}
										<span class="text-[10px] {sortKey === col.key ? 'opacity-100' : 'opacity-0'}">{sortDesc ? '▼' : '▲'}</span>
									</button>
								</th>
							{/each}
							<th class="px-4 py-2.5 text-right text-xs font-medium uppercase tracking-wider text-gray-400">
								{t('prc.table.actions')}
							</th>
						</tr>
					</thead>
					<tbody class="divide-y divide-gray-700/70">
						{#each shown as proc (proc.pid)}
							<tr class="align-top hover:bg-gray-900/40">
								<td class="px-4 py-2 font-mono text-gray-400">{proc.pid}</td>
								<td class="px-4 py-2">
									<button
										type="button"
										onclick={() => (userFilter = userFilter === proc.user ? 'all' : proc.user)}
										title={t('prc.filterUser')}
										class="cursor-pointer rounded bg-gray-700/60 px-1.5 py-0.5 text-xs text-gray-200 hover:bg-gray-600"
									>
										{proc.user}
									</button>
								</td>
								{#each [proc.cpu, proc.ram] as value, i (i)}
									<td class="w-32 px-4 py-2">
										<div class="font-mono text-xs {level(value).text}">{value.toFixed(1)}</div>
										<div class="mt-1 h-1 overflow-hidden rounded-full bg-gray-700">
											<div class="h-full rounded-full {level(value).bar}" style="width: {Math.min(100, value)}%"></div>
										</div>
									</td>
								{/each}
								<td class="max-w-0 px-4 py-2">
									<button
										type="button"
										onclick={() => (expandedPid = expandedPid === proc.pid ? null : proc.pid)}
										title={proc.command}
										class="block w-full cursor-pointer text-left font-mono text-xs text-gray-300 hover:text-white {expandedPid === proc.pid
											? 'break-all whitespace-pre-wrap'
											: 'truncate'}"
									>
										{proc.command}
									</button>
								</td>
								<td class="px-4 py-2 text-right">
									<button
										type="button"
										onclick={() => openKill(proc)}
										class="cursor-pointer rounded-md border border-red-700/60 px-2.5 py-1 text-xs text-red-300 transition-colors hover:bg-red-600 hover:text-white"
									>
										{t('prc.kill')}
									</button>
								</td>
							</tr>
						{:else}
							<tr>
								<td colspan="6" class="px-4 py-8 text-center text-sm text-gray-400">{t('prc.noMatch')}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>

			<div class="flex flex-wrap items-center justify-between gap-2 border-t border-gray-700 px-4 py-2.5 text-xs text-gray-500">
				<span>
					{t('prc.showing')
						.replace('{shown}', String(shown.length))
						.replace('{total}', String(filtered.length))}
					{#if filtered.length > shown.length}
						<button type="button" onclick={() => (pageSize = 500)} class="ml-2 cursor-pointer text-blue-300 hover:text-blue-200">
							{t('prc.showMore')}
						</button>
					{/if}
				</span>
				<span>
					{#if updatedAt}{t('prc.updated').replace('{time}', updatedAt.toLocaleTimeString())}{/if}
					{#if autoRefresh}· {t('prc.everyN').replace('{n}', String(intervalSec))}{/if}
				</span>
			</div>
		</div>
	{/if}
</div>

{#if killTarget}
	<div class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4">
		<div role="dialog" aria-modal="true" aria-labelledby="kill-title" class="w-full max-w-lg rounded-xl border border-gray-700 bg-gray-800 p-5 shadow-xl">
			<h3 id="kill-title" class="text-lg font-semibold text-white">
				{t('prc.killConfirm.label')} <span class="font-mono">{killTarget.pid}</span>
			</h3>
			<div class="mt-3 rounded-lg bg-gray-950 p-3 font-mono text-xs break-all text-gray-300">{killTarget.command}</div>
			<div class="mt-2 text-xs text-gray-400">
				{t('prc.table.user')}: <span class="text-gray-200">{killTarget.user}</span> · CPU {killTarget.cpu.toFixed(1)}% · RAM {killTarget.ram.toFixed(1)}%
			</div>
			<label for="kill-signal" class="mt-4 mb-1 block text-xs uppercase tracking-wider text-gray-400">{t('prc.signal.label')}</label>
			<select id="kill-signal" bind:value={killSignal} class="w-full cursor-pointer {controlClass}">
				<option value="TERM">{t('prc.signal.term')}</option>
				<option value="KILL">{t('prc.signal.kill')}</option>
				<option value="HUP">{t('prc.signal.hup')}</option>
				<option value="INT">{t('prc.signal.int')}</option>
			</select>
			{#if killSignal === 'KILL'}
				<p class="mt-2 text-xs text-yellow-300">{t('prc.killWarn')}</p>
			{/if}
			<div class="mt-5 flex justify-end gap-2">
				<button
					type="button"
					onclick={() => (killTarget = null)}
					disabled={killing}
					class="cursor-pointer rounded-lg bg-gray-700 px-4 py-2 text-sm text-gray-200 hover:bg-gray-600"
				>
					{t('prc.cancel')}
				</button>
				<button
					type="button"
					onclick={killProcess}
					disabled={killing}
					class="cursor-pointer rounded-lg bg-red-600 px-4 py-2 text-sm font-medium text-white hover:bg-red-700 disabled:opacity-60"
				>
					{t('prc.confirmKill')}
				</button>
			</div>
		</div>
	</div>
{/if}
