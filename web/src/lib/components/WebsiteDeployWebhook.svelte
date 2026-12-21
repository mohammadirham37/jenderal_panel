<script lang="ts">
	import { api } from '#lib/api.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	// Auto deploy on push: enables the website's git webhook, shows the URL
	// and the secret (once), and how to add it to the chosen Git host.
	type Provider = 'github' | 'gitlab' | 'bitbucket' | 'custom';

	interface Props {
		websiteID: string;
		/** Repository URL and branch currently in the form above. */
		repo: string;
		branch: string;
		/** What the webhook deploys now (from the website record). */
		storedRepo?: string;
		storedBranch?: string;
		enabled?: boolean;
		provider?: Provider;
		canUpdate?: boolean;
	}

	let {
		websiteID,
		repo,
		branch,
		storedRepo = $bindable(''),
		storedBranch = $bindable(''),
		enabled = $bindable(false),
		provider = 'github',
		canUpdate = true
	}: Props = $props();

	let busy = $state(false);
	let secret = $state('');
	let confirm = $state<'' | 'regenerate' | 'disable'>('');
	let copied = $state('');

	const providerNames: Record<Provider, string> = { github: 'GitHub', gitlab: 'GitLab', bitbucket: 'Bitbucket', custom: 'Git host' };

	let endpoint = $derived(`/api/v1/websites/${encodeURIComponent(websiteID)}/deploy-webhook`);
	let webhookURL = $derived(`${typeof window !== 'undefined' ? window.location.origin : ''}${endpoint}`);
	let formReady = $derived(repo.trim() !== '' && branch.trim() !== '');
	let formDiffers = $derived(enabled && formReady && (repo.trim() !== storedRepo || branch.trim() !== storedBranch));
	let curlExample = $derived(`curl -fsS -X POST -H "X-Deploy-Token: ${secret || '<secret>'}" ${webhookURL}`);

	async function configure() {
		if (busy || !formReady) return;
		confirm = '';
		busy = true;
		try {
			const res = await api.put<{ secret: string }>(endpoint, { repo: repo.trim(), branch: branch.trim() });
			secret = res.secret;
			enabled = true;
			storedRepo = repo.trim();
			storedBranch = branch.trim();
			toast.success(translate($language, 'dwh.enabledToast'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'dwh.failed'));
		} finally {
			busy = false;
		}
	}

	async function disable() {
		if (busy) return;
		confirm = '';
		busy = true;
		try {
			await api.del(endpoint);
			secret = '';
			enabled = false;
			toast.success(translate($language, 'dwh.disabledToast'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'dwh.failed'));
		} finally {
			busy = false;
		}
	}

	async function copy(key: string, text: string) {
		try {
			await navigator.clipboard.writeText(text);
			copied = key;
			setTimeout(() => {
				if (copied === key) copied = '';
			}, 1500);
		} catch {
			/* clipboard unavailable: the text stays selectable */
		}
	}
</script>

<div class="space-y-3 border-t border-gray-700 pt-4">
	<div>
		<h4 class="text-sm font-semibold text-white">{translate($language, 'dwh.title')}</h4>
		<p class="mt-0.5 text-xs text-gray-400">{translate($language, 'dwh.subtitle')}</p>
	</div>

	<p class="text-xs {enabled ? 'text-green-300' : 'text-gray-400'}">
		{enabled
			? translate($language, 'dwh.active').replace('{branch}', storedBranch || '—').replace('{repo}', storedRepo || '—')
			: translate($language, 'dwh.inactive')}
	</p>

	{#if enabled || secret}
		<div class="space-y-1">
			<span class="text-xs text-gray-400">{translate($language, 'dwh.url')}</span>
			<div class="flex items-center gap-2">
				<code class="min-w-0 flex-1 overflow-x-auto whitespace-nowrap rounded bg-gray-950 px-3 py-2 font-mono text-xs text-gray-200">{webhookURL}</code>
				<button type="button" onclick={() => copy('url', webhookURL)} class="cursor-pointer rounded border border-gray-600 px-2.5 py-1.5 text-xs text-gray-200 hover:bg-gray-700">
					{copied === 'url' ? translate($language, 'dwh.copied') : translate($language, 'dwh.copy')}
				</button>
			</div>
		</div>
	{/if}

	{#if secret}
		<div class="space-y-1">
			<span class="text-xs text-yellow-300">{translate($language, 'dwh.secret')}</span>
			<div class="flex items-center gap-2">
				<code class="min-w-0 flex-1 overflow-x-auto whitespace-nowrap rounded bg-gray-950 px-3 py-2 font-mono text-xs text-gray-100">{secret}</code>
				<button type="button" onclick={() => copy('secret', secret)} class="cursor-pointer rounded border border-gray-600 px-2.5 py-1.5 text-xs text-gray-200 hover:bg-gray-700">
					{copied === 'secret' ? translate($language, 'dwh.copied') : translate($language, 'dwh.copy')}
				</button>
			</div>
			<p class="text-xs text-gray-500">{translate($language, 'dwh.secretHint')}</p>
		</div>
	{/if}

	{#if enabled || secret}
		<div class="rounded border border-gray-700 bg-gray-900 p-3 text-xs text-gray-300">
			<p class="mb-1 font-medium text-gray-200">{translate($language, 'dwh.howTo').replace('{provider}', providerNames[provider])}</p>
			{#if provider === 'custom'}
				<p>{translate($language, 'dwh.custom')}</p>
				<pre class="mt-1 overflow-x-auto rounded bg-gray-950 px-3 py-2 font-mono text-gray-200">{curlExample}</pre>
			{:else}
				<p>{translate($language, `dwh.${provider}`)}</p>
			{/if}
			<p class="mt-2 text-gray-500">{translate($language, 'dwh.branchNote')}</p>
			<p class="mt-1 text-gray-500">{translate($language, 'dwh.reachNote')}</p>
		</div>
	{/if}

	{#if canUpdate}
		<div class="flex flex-wrap items-center gap-2 text-sm">
			{#if confirm}
				<span class="text-xs text-gray-300">{translate($language, confirm === 'disable' ? 'dwh.disableConfirm' : 'dwh.regenerateConfirm')}</span>
				<button type="button" onclick={confirm === 'disable' ? disable : configure} disabled={busy} class="cursor-pointer rounded bg-red-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-red-700 disabled:opacity-50">{translate($language, 'dwh.yes')}</button>
				<button type="button" onclick={() => (confirm = '')} class="cursor-pointer px-2 py-1.5 text-xs text-gray-300">{translate($language, 'dwh.cancel')}</button>
			{:else if !enabled}
				<button type="button" onclick={configure} disabled={busy || !formReady} class="cursor-pointer rounded bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-blue-700 disabled:opacity-50">{translate($language, 'dwh.enable')}</button>
				<span class="text-xs text-gray-500">{translate($language, formReady ? 'dwh.enableHint' : 'dwh.needRepo')}</span>
			{:else}
				{#if formDiffers}
					<button type="button" onclick={() => (confirm = 'regenerate')} disabled={busy} class="cursor-pointer rounded bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-blue-700 disabled:opacity-50">{translate($language, 'dwh.update')}</button>
				{:else}
					<button type="button" onclick={() => (confirm = 'regenerate')} disabled={busy || !formReady} class="cursor-pointer rounded border border-gray-600 bg-gray-700 px-3 py-1.5 text-xs text-gray-200 hover:bg-gray-600 disabled:opacity-50">{translate($language, 'dwh.regenerate')}</button>
				{/if}
				<button type="button" onclick={() => (confirm = 'disable')} disabled={busy} class="cursor-pointer rounded border border-red-700 bg-red-900/30 px-3 py-1.5 text-xs text-red-300 hover:bg-red-900/50 disabled:opacity-50">{translate($language, 'dwh.disable')}</button>
			{/if}
		</div>
		{#if formDiffers && !confirm}
			<p class="text-xs text-yellow-300">{translate($language, 'dwh.updateHint')}</p>
		{/if}
	{/if}
</div>
