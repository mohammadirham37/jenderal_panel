<script lang="ts">
	import { api } from '#lib/api.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	// Per-site PHP-FPM process manager (internal/website/fpmpool.go).

	interface Props {
		websiteID: string;
	}

	let { websiteID }: Props = $props();

	type Pool = {
		pm: 'dynamic' | 'ondemand' | 'static';
		max_children: number;
		start_servers: number;
		min_spare_servers: number;
		max_spare_servers: number;
		max_requests: number;
		process_idle_timeout: number;
	};
	type View = Pool & { defaults: Pool; php_version: string; memory_total_mb: number };

	// Typical memory of one PHP-FPM worker for a framework app.
	const perWorkerMB = 60;

	let pool = $state<Pool | null>(null);
	let defaults = $state<Pool | null>(null);
	let phpVersion = $state('');
	let memoryMB = $state(0);
	let loading = $state(false);
	let saving = $state(false);
	let error = $state('');

	const t = (key: string) => translate($language, key);

	const spareInvalid = $derived(
		pool?.pm === 'dynamic' &&
			!(
				pool.min_spare_servers >= 1 &&
				pool.min_spare_servers <= pool.start_servers &&
				pool.start_servers <= pool.max_spare_servers &&
				pool.max_spare_servers <= pool.max_children
			)
	);
	const estimateMB = $derived((pool?.max_children ?? 0) * perWorkerMB);
	const ramPct = $derived(memoryMB > 0 ? Math.round((estimateMB / memoryMB) * 100) : 0);

	function pick(v: Pool): Pool {
		return {
			pm: v.pm,
			max_children: v.max_children,
			start_servers: v.start_servers,
			min_spare_servers: v.min_spare_servers,
			max_spare_servers: v.max_spare_servers,
			max_requests: v.max_requests,
			process_idle_timeout: v.process_idle_timeout
		};
	}

	async function load() {
		if (!websiteID) return;
		loading = true;
		error = '';
		try {
			const v = await api.get<View>(`/api/v1/websites/${encodeURIComponent(websiteID)}/fpm-pool`);
			pool = pick(v);
			defaults = pick(v.defaults);
			phpVersion = v.php_version;
			memoryMB = v.memory_total_mb;
		} catch (err) {
			error = err instanceof Error ? err.message : t('wsfpm.error.load');
		} finally {
			loading = false;
		}
	}

	async function save() {
		if (!pool || saving || spareInvalid) return;
		saving = true;
		try {
			const saved = await api.put<Pool>(`/api/v1/websites/${encodeURIComponent(websiteID)}/fpm-pool`, { ...pool });
			pool = pick(saved);
			toast.success(t('wsfpm.saved'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : t('wsfpm.error.save'));
		} finally {
			saving = false;
		}
	}

	$effect(() => {
		if (websiteID) load();
	});

	const inputClass =
		'w-full rounded-lg border border-gray-600 bg-gray-900 px-2.5 py-2 font-mono text-xs text-gray-200 focus:border-blue-500 focus:outline-none';
	const labelClass = 'mb-1 block text-[11px] font-medium tracking-wider text-gray-400';
</script>

<div class="rounded-xl border border-gray-700 bg-gray-800 p-5">
	<div class="flex flex-wrap items-start justify-between gap-2">
		<div class="min-w-0">
			<h3 class="font-semibold text-white">
				{t('wsfpm.title')}
				{#if phpVersion}<span class="ml-1 font-mono text-xs font-normal text-gray-400">php{phpVersion}-fpm</span>{/if}
			</h3>
			<p class="mt-1 text-xs text-gray-500">{t('wsfpm.desc')}</p>
		</div>
	</div>

	{#if loading && !pool}
		<div class="mt-4 space-y-2">
			{#each Array(3) as _}
				<div class="h-8 animate-pulse rounded bg-gray-700/50"></div>
			{/each}
		</div>
	{:else if error}
		<div class="mt-4 rounded-lg border border-red-700 bg-red-900/30 p-3.5 text-sm text-red-300">{error}</div>
	{:else if pool}
		<div class="mt-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
			<div class="sm:col-span-2 lg:col-span-3">
				<label class={labelClass} for="fpm-pm">{t('wsfpm.pm')}</label>
				<select id="fpm-pm" bind:value={pool.pm} class="{inputClass} cursor-pointer">
					<option value="dynamic">{t('wsfpm.pm.dynamic')}</option>
					<option value="ondemand">{t('wsfpm.pm.ondemand')}</option>
					<option value="static">{t('wsfpm.pm.static')}</option>
				</select>
			</div>
			<div>
				<label class={labelClass} for="fpm-max-children">{t('wsfpm.max_children')}</label>
				<input id="fpm-max-children" type="number" min="1" max="1000" bind:value={pool.max_children} class={inputClass} />
			</div>
			{#if pool.pm === 'dynamic'}
				<div>
					<label class={labelClass} for="fpm-start">{t('wsfpm.start_servers')}</label>
					<input id="fpm-start" type="number" min="1" bind:value={pool.start_servers} class={inputClass} />
				</div>
				<div>
					<label class={labelClass} for="fpm-min-spare">{t('wsfpm.min_spare_servers')}</label>
					<input id="fpm-min-spare" type="number" min="1" bind:value={pool.min_spare_servers} class={inputClass} />
				</div>
				<div>
					<label class={labelClass} for="fpm-max-spare">{t('wsfpm.max_spare_servers')}</label>
					<input id="fpm-max-spare" type="number" min="1" bind:value={pool.max_spare_servers} class={inputClass} />
				</div>
			{/if}
			{#if pool.pm === 'ondemand'}
				<div>
					<label class={labelClass} for="fpm-idle">{t('wsfpm.idle_timeout')}</label>
					<input id="fpm-idle" type="number" min="1" max="3600" bind:value={pool.process_idle_timeout} class={inputClass} />
				</div>
			{/if}
			<div>
				<label class={labelClass} for="fpm-max-requests">{t('wsfpm.max_requests')}</label>
				<input id="fpm-max-requests" type="number" min="0" max="100000" bind:value={pool.max_requests} class={inputClass} />
			</div>
		</div>

		{#if spareInvalid}
			<p class="mt-3 text-xs text-red-400">{t('wsfpm.error.spare')}</p>
		{/if}

		<p class="mt-3 text-xs text-gray-400">
			{t('wsfpm.estimate').replace('{mb}', String(perWorkerMB)).replace('{total}', String(estimateMB))}
			{#if memoryMB > 0}
				{t('wsfpm.estimate_ram').replace('{ram}', String(memoryMB)).replace('{pct}', String(ramPct))}
			{/if}
		</p>
		{#if ramPct > 75}
			<p class="mt-1 text-xs text-yellow-300">{t('wsfpm.warn_ram')}</p>
		{/if}

		<div class="mt-4 flex flex-wrap items-center gap-2">
			<button
				type="button"
				onclick={save}
				disabled={saving || spareInvalid}
				class="cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50"
			>
				{saving ? t('wsphp.saving') : t('wsphp.saveApply')}
			</button>
			{#if defaults}
				<button
					type="button"
					onclick={() => (pool = { ...defaults! })}
					class="cursor-pointer rounded-lg border border-gray-600 px-3 py-2 text-xs text-gray-300 transition hover:bg-gray-700"
				>
					{t('wsfpm.reset')}
				</button>
			{/if}
		</div>
		<p class="mt-3 text-[11px] text-gray-500">{t('wsfpm.hint')}</p>
	{/if}
</div>
