<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { api } from '#lib/api.js';
	import { hasPermission, permissions } from '#lib/stores/auth.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	// Composer/npm dependencies of every website checked against OSV.dev
	// (internal/depaudit). Shown in the Security Center, grouped per website,
	// and on a website's Dependencies tab (websiteID set) for that site only.

	interface Props {
		websiteID?: string;
	}

	let { websiteID = '' }: Props = $props();
	const siteMode = $derived(websiteID !== '');

	type Scan = {
		id: string;
		trigger: string;
		status: 'running' | 'completed' | 'failed';
		error: string;
		sites: number;
		packages: number;
		findings: number;
		started_at: string;
		finished_at: string;
	};
	type Finding = {
		website_id: string;
		domain: string;
		ecosystem: string;
		package: string;
		version: string;
		dev: boolean;
		lockfile: string;
		vuln_id: string;
		aliases: string[];
		severity: string;
		summary: string;
		fixed_version: string;
		url: string;
	};
	type Report = { scan: Scan | null; completed: Scan | null; findings: Finding[] };
	type PackageGroup = {
		key: string;
		ecosystem: string;
		name: string;
		version: string;
		dev: boolean;
		lockfile: string;
		worst: string;
		fixed: string;
		vulns: Finding[];
	};
	type SiteGroup = {
		websiteID: string;
		domain: string;
		worst: string;
		counts: Record<string, number>;
		total: number;
		packages: PackageGroup[];
	};

	let report = $state<Report | null>(null);
	let loading = $state(true);
	let error = $state('');
	let starting = $state(false);

	// Filters
	let showDev = $state(true);
	let query = $state('');
	let siteFilter = $state('all');
	let severityFilter = $state('all');
	let ecosystemFilter = $state('all');
	let expanded = $state<Record<string, boolean>>({});
	let initialized = false;

	const t = (key: string) => translate($language, key);
	const canScan = $derived(!siteMode && hasPermission($permissions, 'security.manage'));
	const running = $derived(report?.scan?.status === 'running');
	const severities = ['critical', 'high', 'medium', 'low', 'unknown'];
	const rank = (s: string) => {
		const i = severities.indexOf(s);
		return i === -1 ? severities.length : i;
	};

	const tone: Record<string, string> = {
		critical: 'bg-red-900/60 text-red-200 border-red-700',
		high: 'bg-orange-900/60 text-orange-200 border-orange-700',
		medium: 'bg-yellow-900/50 text-yellow-200 border-yellow-700',
		low: 'bg-gray-700 text-gray-200 border-gray-600',
		unknown: 'bg-gray-800 text-gray-400 border-gray-600'
	};
	const accent: Record<string, string> = {
		critical: 'border-l-red-500',
		high: 'border-l-orange-500',
		medium: 'border-l-yellow-500',
		low: 'border-l-gray-500',
		unknown: 'border-l-gray-600'
	};
	const tileText: Record<string, string> = {
		critical: 'text-red-300',
		high: 'text-orange-300',
		medium: 'text-yellow-300',
		low: 'text-gray-200',
		unknown: 'text-gray-400'
	};

	// Findings after the dev toggle only: the base for counts and dropdowns.
	const base = $derived((report?.findings ?? []).filter((f) => showDev || !f.dev));

	const siteOptions = $derived.by(() => {
		const map = new Map<string, { domain: string; count: number }>();
		for (const f of base) {
			const entry = map.get(f.website_id) ?? { domain: f.domain, count: 0 };
			entry.count++;
			map.set(f.website_id, entry);
		}
		return [...map.entries()]
			.map(([id, v]) => ({ id, ...v }))
			.sort((a, b) => a.domain.localeCompare(b.domain));
	});

	const visible = $derived.by(() => {
		const q = query.trim().toLowerCase();
		return base.filter((f) => {
			if (siteFilter !== 'all' && f.website_id !== siteFilter) return false;
			if (severityFilter !== 'all' && f.severity !== severityFilter) return false;
			if (ecosystemFilter !== 'all' && f.ecosystem !== ecosystemFilter) return false;
			if (!q) return true;
			return (
				f.package.toLowerCase().includes(q) ||
				f.vuln_id.toLowerCase().includes(q) ||
				f.aliases.some((a) => a.toLowerCase().includes(q)) ||
				f.summary.toLowerCase().includes(q)
			);
		});
	});

	const totals = $derived(
		Object.fromEntries(severities.map((s) => [s, base.filter((f) => f.severity === s).length]))
	);
	const affectedSites = $derived(new Set(base.map((f) => f.website_id)).size);
	const filtersActive = $derived(
		query.trim() !== '' || siteFilter !== 'all' || severityFilter !== 'all' || ecosystemFilter !== 'all'
	);

	const groups = $derived.by<SiteGroup[]>(() => {
		const sites = new Map<string, SiteGroup>();
		for (const f of visible) {
			let site = sites.get(f.website_id);
			if (!site) {
				site = {
					websiteID: f.website_id,
					domain: f.domain,
					worst: 'unknown',
					counts: Object.fromEntries(severities.map((s) => [s, 0])),
					total: 0,
					packages: []
				};
				sites.set(f.website_id, site);
			}
			site.counts[f.severity] = (site.counts[f.severity] ?? 0) + 1;
			site.total++;
			if (rank(f.severity) < rank(site.worst)) site.worst = f.severity;

			const key = `${f.ecosystem}|${f.package}|${f.version}|${f.lockfile}`;
			let pkg = site.packages.find((p) => p.key === key);
			if (!pkg) {
				pkg = {
					key,
					ecosystem: f.ecosystem,
					name: f.package,
					version: f.version,
					dev: f.dev,
					lockfile: f.lockfile,
					worst: f.severity,
					fixed: '',
					vulns: []
				};
				site.packages.push(pkg);
			}
			pkg.vulns.push(f);
			if (rank(f.severity) < rank(pkg.worst)) pkg.worst = f.severity;
			if (f.fixed_version && (!pkg.fixed || compareVersions(f.fixed_version, pkg.fixed) > 0)) {
				pkg.fixed = f.fixed_version;
			}
		}
		const list = [...sites.values()];
		for (const site of list) {
			site.packages.sort((a, b) => rank(a.worst) - rank(b.worst) || a.name.localeCompare(b.name));
			for (const p of site.packages) p.vulns.sort((a, b) => rank(a.severity) - rank(b.severity));
		}
		return list.sort(
			(a, b) =>
				rank(a.worst) - rank(b.worst) ||
				(b.counts.critical ?? 0) - (a.counts.critical ?? 0) ||
				(b.counts.high ?? 0) - (a.counts.high ?? 0) ||
				b.total - a.total ||
				a.domain.localeCompare(b.domain)
		);
	});

	// Open the sites with critical/high findings the first time results load.
	$effect(() => {
		if (initialized || groups.length === 0) return;
		initialized = true;
		const next: Record<string, boolean> = {};
		for (const g of groups) next[g.websiteID] = g.worst === 'critical' || g.worst === 'high';
		if (!Object.values(next).some(Boolean)) next[groups[0].websiteID] = true;
		expanded = next;
	});

	// Choosing one website in the dropdown opens it.
	$effect(() => {
		const id = siteFilter;
		if (id !== 'all') untrack(() => (expanded = { ...expanded, [id]: true }));
	});

	function compareVersions(a: string, b: string): number {
		const pa = a.replace(/^v/, '').split(/[.-]/);
		const pb = b.replace(/^v/, '').split(/[.-]/);
		for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
			const x = Number(pa[i] ?? 0);
			const y = Number(pb[i] ?? 0);
			if (Number.isNaN(x) || Number.isNaN(y)) {
				const c = String(pa[i] ?? '').localeCompare(String(pb[i] ?? ''));
				if (c !== 0) return c;
			} else if (x !== y) return x - y;
		}
		return 0;
	}

	function isOpen(id: string) {
		return siteMode || !!expanded[id];
	}

	function toggle(id: string) {
		expanded = { ...expanded, [id]: !expanded[id] };
	}

	function setAll(open: boolean) {
		expanded = Object.fromEntries(groups.map((g) => [g.websiteID, open]));
	}

	function resetFilters() {
		query = '';
		siteFilter = 'all';
		severityFilter = 'all';
		ecosystemFilter = 'all';
	}

	async function load() {
		try {
			report = await api.get<Report>(
				siteMode
					? `/api/v1/websites/${encodeURIComponent(websiteID)}/dependencies`
					: '/api/v1/security/dependencies'
			);
			error = '';
		} catch (err) {
			error = err instanceof Error ? err.message : t('sec.deps.loadFailed');
		} finally {
			loading = false;
		}
	}

	async function scanNow() {
		starting = true;
		try {
			await api.post('/api/v1/security/dependencies/scan');
			toast.success(t('sec.deps.started'));
			await load();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : t('sec.deps.startFailed'));
		} finally {
			starting = false;
		}
	}

	function updateCommand(p: PackageGroup) {
		return (p.ecosystem === 'Packagist' ? 'composer update ' : 'npm update ') + p.name;
	}

	async function copy(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			toast.success(t('sec.deps.copied'));
		} catch {
			toast.error(t('sec.deps.copyFailed'));
		}
	}

	function ecosystemLabel(e: string) {
		return e === 'Packagist' ? 'Composer' : e;
	}

	function when(value?: string) {
		return value ? new Date(value).toLocaleString() : '—';
	}

	onMount(() => {
		void load();
	});

	$effect(() => {
		if (!running) return;
		const timer = setInterval(load, 3000);
		return () => clearInterval(timer);
	});

	const selectClass =
		'cursor-pointer rounded-lg border border-gray-600 bg-gray-900 px-2.5 py-2 text-xs text-gray-200 focus:border-blue-500 focus:outline-none';
</script>

<section class="rounded-xl border border-gray-700 bg-gray-800 p-5">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div class="min-w-0">
			<h3 class="font-semibold text-white">{t('sec.deps.title')}</h3>
			<p class="mt-1 text-sm text-gray-400">{siteMode ? t('sec.deps.siteDesc') : t('sec.deps.desc')}</p>
			<p class="mt-1 text-xs text-gray-500">{t('sec.deps.privacy')}</p>
		</div>
		{#if canScan}
			<button
				type="button"
				onclick={scanNow}
				disabled={starting || running}
				class="cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50"
			>
				{running ? t('sec.deps.scanning') : t('sec.deps.scanNow')}
			</button>
		{/if}
	</div>

	{#if loading}
		<p class="mt-4 text-sm text-gray-400">{t('sec.deps.loading')}</p>
	{:else if error}
		<p class="mt-4 text-sm text-red-400">{error}</p>
	{:else if report}
		<div class="mt-4 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-gray-400">
			{#if running}
				<span class="flex items-center gap-1.5 text-blue-300">
					<span class="h-2 w-2 animate-pulse rounded-full bg-blue-400"></span>{t('sec.deps.running')}
				</span>
			{:else if report.scan?.status === 'failed'}
				<span class="text-red-400">{t('sec.deps.failed').replace('{error}', report.scan.error)}</span>
			{/if}
			{#if report.completed}
				<span>{t('sec.deps.lastScan').replace('{time}', when(report.completed.finished_at))}</span>
				<span class:hidden={siteMode}>
					{t('sec.deps.scope')
						.replace('{sites}', String(report.completed.sites))
						.replace('{packages}', String(report.completed.packages))}
				</span>
			{/if}
		</div>

		{#if !report.completed}
			<p class="mt-4 text-sm text-gray-400">
				{running ? t('sec.deps.firstScan') : siteMode ? t('sec.deps.siteNever') : t('sec.deps.never')}
			</p>
		{:else if base.length === 0}
			<div class="mt-4 rounded-lg border border-green-800 bg-green-900/20 p-4 text-sm text-green-300">
				{t('sec.deps.none')}
			</div>
			<label class="mt-3 flex cursor-pointer items-center gap-2 text-xs text-gray-400">
				<input type="checkbox" bind:checked={showDev} />
				{t('sec.deps.showDev')}
			</label>
		{:else}
			<!-- Summary tiles: click a severity to filter by it. -->
			<div class="mt-4 grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-5">
				<div class="rounded-lg border border-gray-700 bg-gray-900/60 p-3" class:hidden={siteMode}>
					<div class="text-[11px] uppercase tracking-wider text-gray-400">{t('sec.deps.affectedSites')}</div>
					<div class="mt-1 text-2xl font-semibold text-white">{affectedSites}</div>
				</div>
				{#each severities.filter((s) => s !== 'unknown' || totals.unknown > 0) as s (s)}
					<button
						type="button"
						onclick={() => (severityFilter = severityFilter === s ? 'all' : s)}
						aria-pressed={severityFilter === s}
						class="cursor-pointer rounded-lg border bg-gray-900/60 p-3 text-left transition hover:bg-gray-900 {severityFilter === s
							? 'border-blue-500 ring-1 ring-blue-500'
							: 'border-gray-700'}"
					>
						<div class="text-[11px] uppercase tracking-wider text-gray-400">{t('sec.deps.sev.' + s)}</div>
						<div class="mt-1 text-2xl font-semibold {totals[s] > 0 ? tileText[s] : 'text-gray-600'}">{totals[s]}</div>
					</button>
				{/each}
			</div>

			<!-- Filters -->
			<div class="mt-4 flex flex-wrap items-center gap-2">
				<input
					type="search"
					bind:value={query}
					placeholder={t('sec.deps.search')}
					aria-label={t('sec.deps.search')}
					class="min-w-48 flex-1 rounded-lg border border-gray-600 bg-gray-900 px-3 py-2 text-xs text-gray-200 placeholder:text-gray-500 focus:border-blue-500 focus:outline-none"
				/>
				<select bind:value={siteFilter} aria-label={t('sec.deps.filterSite')} class="{selectClass}" class:hidden={siteMode}>
					<option value="all">{t('sec.deps.allSites')} ({siteOptions.length})</option>
					{#each siteOptions as o (o.id)}
						<option value={o.id}>{o.domain} ({o.count})</option>
					{/each}
				</select>
				<select bind:value={severityFilter} aria-label={t('sec.deps.filterSeverity')} class={selectClass}>
					<option value="all">{t('sec.deps.allSeverities')}</option>
					{#each severities as s (s)}
						<option value={s}>{t('sec.deps.sev.' + s)}</option>
					{/each}
				</select>
				<select bind:value={ecosystemFilter} aria-label={t('sec.deps.filterEcosystem')} class={selectClass}>
					<option value="all">{t('sec.deps.allEcosystems')}</option>
					<option value="Packagist">Composer</option>
					<option value="npm">npm</option>
				</select>
				<label class="flex cursor-pointer items-center gap-2 px-1 text-xs text-gray-400">
					<input type="checkbox" bind:checked={showDev} />
					{t('sec.deps.showDev')}
				</label>
			</div>

			<div class="mt-3 flex flex-wrap items-center justify-between gap-2 text-xs text-gray-400">
				<span>
					{t('sec.deps.showing')
						.replace('{findings}', String(visible.length))
						.replace('{sites}', String(groups.length))}
					{#if filtersActive}
						<button type="button" onclick={resetFilters} class="ml-2 cursor-pointer text-blue-300 hover:text-blue-200">
							{t('sec.deps.resetFilters')}
						</button>
					{/if}
				</span>
				{#if groups.length > 1 && !siteMode}
					<span class="flex gap-3">
						<button type="button" onclick={() => setAll(true)} class="cursor-pointer hover:text-gray-200">{t('sec.deps.expandAll')}</button>
						<button type="button" onclick={() => setAll(false)} class="cursor-pointer hover:text-gray-200">{t('sec.deps.collapseAll')}</button>
					</span>
				{/if}
			</div>

			{#if groups.length === 0}
				<p class="mt-4 rounded-lg border border-gray-700 p-4 text-sm text-gray-400">{t('sec.deps.noMatch')}</p>
			{:else}
				<div class="mt-3 space-y-3">
					{#each groups as g (g.websiteID)}
						<div class="overflow-hidden rounded-lg border border-l-4 border-gray-700 bg-gray-900/40 {accent[g.worst]}">
							<button
								type="button"
								onclick={() => toggle(g.websiteID)}
								aria-expanded={isOpen(g.websiteID)}
								class="flex w-full cursor-pointer flex-wrap items-center gap-3 px-4 py-3 text-left hover:bg-gray-900/60"
							>
								<svg
									class="h-4 w-4 shrink-0 text-gray-400 transition-transform {isOpen(g.websiteID) ? 'rotate-90' : ''}"
									viewBox="0 0 20 20"
									fill="currentColor"
									aria-hidden="true"
								>
									<path fill-rule="evenodd" d="M7.21 14.77a.75.75 0 0 1 .02-1.06L11.17 10 7.23 6.29a.75.75 0 1 1 1.04-1.08l4.5 4.25a.75.75 0 0 1 0 1.08l-4.5 4.25a.75.75 0 0 1-1.06-.02Z" clip-rule="evenodd" />
								</svg>
								<span class="min-w-0 flex-1 truncate font-medium text-white">{g.domain}</span>
								<span class="flex flex-wrap items-center gap-1.5">
									{#each severities as s (s)}
										{#if g.counts[s] > 0}
											<span class="rounded-full border px-2 py-0.5 text-[11px] {tone[s]}">
												{g.counts[s]} {t('sec.deps.sev.' + s)}
											</span>
										{/if}
									{/each}
								</span>
								<span class="text-xs text-gray-500">
									{t('sec.deps.packagesCount').replace('{n}', String(g.packages.length))}
								</span>
							</button>

							{#if isOpen(g.websiteID)}
								<ul class="divide-y divide-gray-700/70 border-t border-gray-700">
									{#each g.packages as p (p.key)}
										<li class="px-4 py-3">
											<div class="flex flex-wrap items-center gap-2">
												<span class="rounded border px-2 py-0.5 text-[10px] font-semibold uppercase {tone[p.worst] ?? tone.unknown}">
													{t('sec.deps.sev.' + p.worst)}
												</span>
												<span class="font-mono text-sm text-gray-100">{p.name}</span>
												<span class="font-mono text-xs text-gray-400">{p.version}</span>
												<span class="rounded bg-gray-700/70 px-1.5 py-0.5 text-[10px] text-gray-300">{ecosystemLabel(p.ecosystem)}</span>
												{#if p.dev}
													<span class="rounded bg-gray-700 px-1.5 py-0.5 text-[10px] uppercase text-gray-300">dev</span>
												{/if}
												<span class="text-[11px] text-gray-500">{p.lockfile}</span>
												<span class="ml-auto flex items-center gap-2">
													{#if p.fixed}
														<span class="text-xs text-green-300">{t('sec.deps.fixedIn').replace('{version}', p.fixed)}</span>
														<button
															type="button"
															onclick={() => copy(updateCommand(p))}
															title={t('sec.deps.copy')}
															class="cursor-pointer rounded border border-gray-600 bg-gray-950 px-2 py-0.5 font-mono text-[11px] text-gray-300 hover:border-gray-500 hover:text-white"
														>
															{updateCommand(p)}
														</button>
													{:else}
														<span class="text-xs text-yellow-300">{t('sec.deps.noFix')}</span>
													{/if}
												</span>
											</div>
											<ul class="mt-2 space-y-1.5 border-l border-gray-700 pl-3">
												{#each p.vulns as v (v.vuln_id)}
													<li class="text-xs">
														<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
															<span class="h-1.5 w-1.5 rounded-full {v.severity === 'critical' ? 'bg-red-400' : v.severity === 'high' ? 'bg-orange-400' : v.severity === 'medium' ? 'bg-yellow-400' : 'bg-gray-400'}"></span>
															<a href={v.url} target="_blank" rel="noopener noreferrer" class="font-mono text-blue-300 hover:text-blue-200">
																{v.vuln_id}
															</a>
															{#each v.aliases as alias (alias)}
																<span class="font-mono text-gray-400">{alias}</span>
															{/each}
															{#if p.vulns.length > 1}
																<span class="text-gray-500">· {t('sec.deps.sev.' + v.severity)}</span>
																{#if v.fixed_version && v.fixed_version !== p.fixed}
																	<span class="text-gray-500">· {t('sec.deps.fixedIn').replace('{version}', v.fixed_version)}</span>
																{/if}
															{/if}
														</div>
														{#if v.summary}
															<p class="mt-0.5 text-gray-300">{v.summary}</p>
														{/if}
													</li>
												{/each}
											</ul>
										</li>
									{/each}
								</ul>
							{/if}
						</div>
					{/each}
				</div>
			{/if}
		{/if}
	{/if}
</section>
