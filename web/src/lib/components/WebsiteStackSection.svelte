<script lang="ts">
	import { api } from '#lib/api.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	// Change technology: switches a website to another template (for example
	// Laravel → Go) without touching its files. Config-only on the backend.
	interface StackWebsite {
		id: string;
		domain: string;
		status: string;
		app_type: string;
		app_runtime?: string;
		framework?: string;
		php_version?: string;
		framework_version?: string;
		node_version?: string;
		octane_enabled?: boolean;
		nginx_profile?: string;
	}
	interface Props {
		website: StackWebsite;
		onchanged?: () => void | Promise<void>;
	}
	let { website, onchanged }: Props = $props();

	interface RuntimeOption { version: string; installed: boolean; running: boolean }
	interface ProfileOption { template: string; framework_version: string }
	interface Options { php_versions: RuntimeOption[]; node_versions: string[]; profiles: ProfileOption[]; inertia_adapters: string[] }

	const templates: { value: string; label: string }[] = [
		{ value: 'static', label: 'wl.optStatic' },
		{ value: 'reverse-proxy', label: 'wl.optReverseProxy' },
		{ value: 'php', label: 'wl.optPhp' },
		{ value: 'wordpress', label: 'wl.optWordpress' },
		{ value: 'codeigniter3', label: 'wl.optCi3' },
		{ value: 'codeigniter4', label: 'wl.optCi4' },
		{ value: 'laravel', label: 'wl.optLaravel' },
		{ value: 'go-build', label: 'wl.optGoBuild' },
		{ value: 'go-binary', label: 'wl.optGoBinary' },
		{ value: 'node', label: 'wst.optNode' },
		{ value: 'python', label: 'wl.optPython' },
		{ value: 'deno', label: 'wl.optDeno' },
		{ value: 'bun', label: 'wl.optBun' }
	];
	const docroots: Record<string, string> = {
		laravel: 'app/public', codeigniter4: 'app/public', 'go-build': 'app/public', 'go-binary': 'app/public'
	};
	const phpTemplates = new Set(['php', 'wordpress', 'codeigniter3', 'codeigniter4', 'laravel']);

	function currentTemplate(w: StackWebsite): string {
		switch (w.app_type) {
			case 'go': return w.app_runtime === 'go-binary' ? 'go-binary' : 'go-build';
			case 'laravel': return w.octane_enabled || w.nginx_profile === 'laravel-octane' ? 'laravel-octane' : 'laravel';
			case 'php':
				if (w.framework === 'codeigniter') return (w.framework_version || '').startsWith('3') ? 'codeigniter3' : 'codeigniter4';
				return 'php';
			default: return w.app_type || 'php';
		}
	}
	function templateLabel(value: string): string {
		if (value === 'laravel-octane') return translate($language, 'wl.optLaravelOctane');
		const t = templates.find((item) => item.value === value);
		return t ? translate($language, t.label) : value;
	}

	const current = $derived(currentTemplate(website));
	const currentLabel = $derived(
		templateLabel(current) + (website.php_version && phpTemplates.has(current.replace('-octane', '')) ? ` · PHP ${website.php_version}` : '')
	);

	let open = $state(false);
	let confirming = $state(false);
	let busy = $state(false);
	let options = $state<Options | null>(null);
	let target = $state('');
	let phpVersion = $state('');
	let laravelVersion = $state('12');
	let frontend = $state('blade');
	let adapter = $state('react');
	let nodeVersion = $state('22');
	let proxyScheme = $state('http');
	let proxyHost = $state('127.0.0.1');
	let proxyPort = $state('');

	const installedPHP = $derived((options?.php_versions || []).filter((v) => v.installed));
	const laravelVersions = $derived([...new Set((options?.profiles || []).filter((p) => p.template === 'laravel').map((p) => p.framework_version))]);
	const needsPHP = $derived(phpTemplates.has(target));
	const newDocroot = $derived(`/home/<user>/${docroots[target] || 'public'}`);
	const canSubmit = $derived(
		!!target && target !== current && !busy &&
		(!needsPHP || !!phpVersion) &&
		(target !== 'reverse-proxy' || (!!proxyHost.trim() && !!proxyPort.trim()))
	);

	async function start() {
		open = true;
		confirming = false;
		if (!options) {
			try {
				options = await api.get<Options>('/api/v1/websites/options');
			} catch (err) {
				toast.error(err instanceof Error ? err.message : translate($language, 'wst.failed'));
			}
		}
		const installed = installedPHP.map((v) => v.version);
		phpVersion = website.php_version && installed.includes(website.php_version) ? website.php_version : installed[installed.length - 1] || '';
		if (laravelVersions.length && !laravelVersions.includes(laravelVersion)) laravelVersion = laravelVersions[laravelVersions.length - 1];
		if (options?.node_versions?.length && !options.node_versions.includes(nodeVersion)) nodeVersion = options.node_versions[0];
	}

	async function apply() {
		if (!canSubmit) return;
		busy = true;
		try {
			const body: Record<string, unknown> = { template: target };
			if (needsPHP) body.php_version = phpVersion;
			if (target === 'laravel') {
				body.framework_version = laravelVersion;
				body.frontend_stack = frontend;
				if (frontend === 'inertia') body.inertia_adapter = adapter;
			}
			if (target === 'node') body.node_version = nodeVersion;
			if (target === 'reverse-proxy') {
				body.proxy_scheme = proxyScheme;
				body.proxy_host = proxyHost.trim();
				body.proxy_port = Number(proxyPort);
			}
			await api.put(`/api/v1/websites/${website.id}/stack`, body);
			toast.success(translate($language, 'wst.done').replace('{stack}', templateLabel(target)));
			open = false;
			confirming = false;
			target = '';
			await onchanged?.();
		} catch (err) {
			confirming = false;
			toast.error(err instanceof Error ? err.message : translate($language, 'wst.failed'));
		} finally {
			busy = false;
		}
	}

	const field = 'w-full rounded-lg border border-gray-600 bg-gray-900 px-2.5 py-1.5 text-xs text-gray-200 focus:border-blue-500 focus:outline-none';
</script>

<div class="p-4 bg-gray-800 border border-gray-700 rounded-lg">
	<div class="flex flex-wrap items-center justify-between gap-2">
		<h3 class="text-sm font-semibold text-white">{translate($language, 'wst.title')}</h3>
		<span class="text-xs text-gray-400">{translate($language, 'wst.current').replace('{stack}', currentLabel)}</span>
	</div>
	<p class="mt-1 text-xs text-gray-500">{translate($language, 'wst.desc')}</p>

	{#if website.status !== 'active' && website.status !== 'failed'}
		<p class="mt-3 text-xs text-gray-500">{translate($language, 'wst.notActive')}</p>
	{:else if !open}
		<button
			type="button"
			onclick={start}
			class="mt-3 rounded-lg bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-blue-700"
		>
			{translate($language, 'wst.change')}
		</button>
	{:else}
		<div class="mt-3 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
			<div>
				<label for="stack-target" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.target')}</label>
				<select id="stack-target" bind:value={target} class={field} disabled={busy || confirming}>
					<option value="" disabled>—</option>
					{#each templates as t (t.value)}
						<option value={t.value} disabled={t.value === current}>{translate($language, t.label)}</option>
					{/each}
				</select>
			</div>
			{#if needsPHP}
				<div>
					<label for="stack-php" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.php')}</label>
					<select id="stack-php" bind:value={phpVersion} class={field} disabled={busy || confirming}>
						{#each installedPHP as v (v.version)}<option value={v.version}>PHP {v.version}</option>{/each}
					</select>
					{#if installedPHP.length === 0}
						<p class="mt-1 text-xs text-yellow-300">{translate($language, 'wst.noPhp')} <a class="underline" href="/php">/php</a></p>
					{/if}
				</div>
			{/if}
			{#if target === 'laravel'}
				<div>
					<label for="stack-laravel" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.laravel')}</label>
					<select id="stack-laravel" bind:value={laravelVersion} class={field} disabled={busy || confirming}>
						{#each laravelVersions as v (v)}<option value={v}>Laravel {v}</option>{/each}
					</select>
				</div>
				<div>
					<label for="stack-frontend" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.frontend')}</label>
					<select id="stack-frontend" bind:value={frontend} class={field} disabled={busy || confirming}>
						<option value="blade">Blade</option><option value="inertia">Inertia</option><option value="livewire">Livewire</option>
					</select>
				</div>
				{#if frontend === 'inertia'}
					<div>
						<label for="stack-adapter" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.adapter')}</label>
						<select id="stack-adapter" bind:value={adapter} class={field} disabled={busy || confirming}>
							{#each options?.inertia_adapters || ['react', 'vue', 'svelte'] as a (a)}<option value={a}>{a}</option>{/each}
						</select>
					</div>
				{/if}
			{/if}
			{#if target === 'node'}
				<div>
					<label for="stack-node" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.node')}</label>
					<select id="stack-node" bind:value={nodeVersion} class={field} disabled={busy || confirming}>
						{#each options?.node_versions || [] as v (v)}<option value={v}>Node.js {v}</option>{/each}
					</select>
				</div>
			{/if}
			{#if target === 'reverse-proxy'}
				<div>
					<label for="stack-scheme" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.proxyScheme')}</label>
					<select id="stack-scheme" bind:value={proxyScheme} class={field} disabled={busy || confirming}>
						<option value="http">HTTP</option><option value="https">HTTPS</option>
					</select>
				</div>
				<div>
					<label for="stack-host" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.proxyHost')}</label>
					<input id="stack-host" type="text" bind:value={proxyHost} class={field} disabled={busy || confirming} />
				</div>
				<div>
					<label for="stack-port" class="mb-1 block text-xs text-gray-400">{translate($language, 'wst.proxyPort')}</label>
					<input id="stack-port" type="number" min="1" max="65535" placeholder="3000" bind:value={proxyPort} class={field} disabled={busy || confirming} />
				</div>
			{/if}
		</div>

		{#if target}
			<div class="mt-3 rounded-lg border border-gray-700 bg-gray-900/60 p-3 text-xs text-gray-400">
				<p class="text-gray-300">{translate($language, 'wst.docroot').replace('{path}', newDocroot)}</p>
				<p class="mt-2 font-medium text-gray-300">{translate($language, 'wst.whatHappens')}</p>
				<ul class="mt-1 list-disc space-y-0.5 pl-4">
					<li>{translate($language, 'wst.keep')}</li>
					<li>{translate($language, 'wst.runtime')}</li>
					<li>{translate($language, 'wst.deploy')}</li>
					{#if target === 'go-build' || target === 'go-binary'}<li>{translate($language, 'wst.goNote')}</li>{/if}
					{#if target === 'laravel'}<li>{translate($language, 'wst.octaneNote')}</li>{/if}
				</ul>
			</div>
		{/if}

		{#if confirming}
			<div class="mt-3 rounded-lg border border-yellow-700 bg-yellow-950 p-3">
				<p class="text-sm font-medium text-yellow-300">
					{translate($language, 'wst.confirm').replace('{domain}', website.domain).replace('{from}', currentLabel).replace('{to}', templateLabel(target))}
				</p>
				<p class="mt-1 text-xs text-yellow-400">{translate($language, 'wst.confirmDesc')}</p>
				<div class="mt-3 flex gap-2">
					<button type="button" onclick={apply} disabled={busy}
						class="rounded-lg bg-yellow-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-yellow-700 disabled:opacity-50">
						{busy ? translate($language, 'wst.busy') : translate($language, 'wst.yes')}
					</button>
					<button type="button" onclick={() => (confirming = false)} disabled={busy}
						class="rounded-lg bg-gray-600 px-3 py-1.5 text-xs text-white transition hover:bg-gray-500">
						{translate($language, 'wst.cancel')}
					</button>
				</div>
			</div>
		{:else}
			<div class="mt-3 flex gap-2">
				<button type="button" onclick={() => (confirming = true)} disabled={!canSubmit}
					class="rounded-lg bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-40">
					{translate($language, 'wst.change')}
				</button>
				<button type="button" onclick={() => { open = false; target = ''; }}
					class="rounded-lg bg-gray-600 px-3 py-1.5 text-xs text-white transition hover:bg-gray-500">
					{translate($language, 'wst.cancel')}
				</button>
			</div>
		{/if}
	{/if}
</div>
