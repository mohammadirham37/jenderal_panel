<script lang="ts">
	import { onMount } from 'svelte';
	import { api } from '#lib/api.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	// Restart the site's app outside the panel: a narrow sudo rule for the
	// owner's SSH account, and a per-site token for deploy scripts.
	interface RestartAccess {
		unit: string;
		ssh_enabled: boolean;
		ssh_user: string;
		ssh_active: boolean;
		ssh_blocker?: string;
		commands: string[];
		token_set: boolean;
		token_created_at?: string;
		hook_path: string;
		journal_watch?: boolean;
		journal_size_bytes?: number;
	}

	interface Props {
		websiteID: string;
		canUpdate?: boolean;
	}

	let { websiteID, canUpdate = true }: Props = $props();

	let status = $state<RestartAccess | null>(null);
	let loading = $state(true);
	let error = $state('');
	let toggling = $state(false);
	let tokenBusy = $state(false);
	let newToken = $state('');
	let confirm = $state<'' | 'regenerate' | 'revoke'>('');
	let copied = $state('');

	let base = $derived(`/api/v1/websites/${encodeURIComponent(websiteID)}/app`);
	let hookURL = $derived(status ? `${typeof window !== 'undefined' ? window.location.origin : ''}${status.hook_path}` : '');
	let curlExample = $derived(`curl -fsS -X POST -H "X-Restart-Token: ${newToken || '<token>'}" ${hookURL}`);

	async function load() {
		error = '';
		try {
			status = await api.get<RestartAccess>(`${base}/restart-access`);
		} catch (err) {
			error = err instanceof Error ? err.message : translate($language, 'apprst.loadFailed');
		} finally {
			loading = false;
		}
	}

	async function toggleSSH() {
		if (!status || toggling) return;
		const next = !status.ssh_enabled;
		toggling = true;
		try {
			status = await api.put<RestartAccess>(`${base}/restart-access`, { ssh_enabled: next });
			toast.success(translate($language, next ? 'apprst.sshOnToast' : 'apprst.sshOffToast'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'apprst.saveFailed'));
		} finally {
			toggling = false;
		}
	}

	async function generateToken() {
		if (tokenBusy) return;
		confirm = '';
		tokenBusy = true;
		try {
			const res = await api.post<{ token: string }>(`${base}/restart-token`, {});
			newToken = res.token;
			await load();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'apprst.tokenFailed'));
		} finally {
			tokenBusy = false;
		}
	}

	async function revokeToken() {
		if (tokenBusy) return;
		confirm = '';
		tokenBusy = true;
		try {
			await api.del(`${base}/restart-token`);
			newToken = '';
			await load();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'apprst.tokenFailed'));
		} finally {
			tokenBusy = false;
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

	function formatDate(value?: string): string {
		if (!value) return '';
		const d = new Date(value);
		return Number.isNaN(d.getTime()) ? value : d.toLocaleString();
	}

	onMount(() => {
		void load();
	});
</script>

<section class="mt-4 rounded-lg border border-gray-700 bg-gray-800 p-5">
	<h3 class="text-lg font-semibold text-white">{translate($language, 'apprst.title')}</h3>
	<p class="mt-0.5 text-sm text-gray-400">{translate($language, 'apprst.subtitle')}</p>

	{#if loading}
		<div class="mt-4 h-24 animate-pulse rounded-lg bg-gray-700/40"></div>
	{:else if error}
		<div class="mt-4 flex items-center justify-between gap-2 rounded-lg border border-red-700 bg-red-900/30 px-3 py-2 text-sm text-red-300">
			<span>{error}</span>
			<button type="button" onclick={load} class="cursor-pointer underline">{translate($language, 'apprst.retry')}</button>
		</div>
	{:else if status}
		<div class="mt-4 space-y-4">
			<!-- SSH sudo rule -->
			<div class="rounded-lg border border-gray-700 bg-gray-900/40 px-4 py-3">
				<div class="flex items-start justify-between gap-4">
					<div class="min-w-0">
						<p class="text-sm font-medium text-white">{translate($language, 'apprst.sshTitle')}</p>
						<p class="mt-0.5 text-xs text-gray-400">
							{#if status.ssh_user}
								{translate($language, 'apprst.sshHint').replace('{user}', status.ssh_user)}
							{:else}
								{translate($language, 'apprst.sshNoUser')}
							{/if}
						</p>
					</div>
					<button
						type="button"
						role="switch"
						aria-checked={status.ssh_enabled}
						aria-label={translate($language, 'apprst.sshTitle')}
						onclick={toggleSSH}
						disabled={!canUpdate || toggling}
						class="relative mt-0.5 inline-flex h-6 w-11 shrink-0 cursor-pointer items-center rounded-full transition disabled:cursor-default disabled:opacity-50 {status.ssh_enabled ? 'bg-green-600' : 'bg-gray-600'}"
					>
						<span class="inline-block h-5 w-5 rounded-full bg-white shadow transition {status.ssh_enabled ? 'translate-x-5.5' : 'translate-x-0.5'}"></span>
					</button>
				</div>
				{#if status.ssh_enabled}
					{#if status.ssh_active}
						<p class="mt-3 text-xs text-green-300">{translate($language, 'apprst.sshActive').replace('{user}', status.ssh_user)}</p>
					{:else}
						<p class="mt-3 text-xs text-yellow-300">
							{translate($language, 'apprst.sshPending')}
							{status.ssh_blocker ?? ''}
						</p>
					{/if}
					<pre class="mt-2 overflow-x-auto rounded-md bg-gray-950 px-3 py-2 font-mono text-xs text-gray-200">{status.commands.map((c) => `sudo ${c}`).join('\n')}</pre>
					{#if status.journal_watch === false}
						<p class="mt-2 text-xs text-gray-400">{translate($language, 'apprst.journalOff')}</p>
					{/if}
					{#if status.journal_size_bytes}
						<p class="mt-2 text-xs text-yellow-300">
							{translate($language, 'apprst.journalLarge').replace('{size}', (status.journal_size_bytes / 1024 ** 3).toFixed(1) + ' GiB')}
						</p>
					{/if}
				{/if}
			</div>

			<!-- Restart token -->
			<div class="rounded-lg border border-gray-700 bg-gray-900/40 px-4 py-3">
				<p class="text-sm font-medium text-white">{translate($language, 'apprst.tokenTitle')}</p>
				<p class="mt-0.5 text-xs text-gray-400">{translate($language, 'apprst.tokenHint')}</p>
				<p class="mt-2 text-xs text-gray-300">
					{status.token_set
						? translate($language, 'apprst.tokenSet').replace('{date}', formatDate(status.token_created_at))
						: translate($language, 'apprst.tokenNone')}
				</p>

				{#if newToken}
					<div class="mt-3 space-y-2">
						<p class="text-xs text-yellow-300">{translate($language, 'apprst.tokenNew')}</p>
						<div class="flex items-center gap-2">
							<code class="min-w-0 flex-1 overflow-x-auto rounded-md bg-gray-950 px-3 py-2 font-mono text-xs text-gray-100">{newToken}</code>
							<button type="button" onclick={() => copy('token', newToken)} class="cursor-pointer rounded-md border border-gray-600 px-2.5 py-1.5 text-xs text-gray-200 hover:bg-gray-700">
								{copied === 'token' ? translate($language, 'apprst.copied') : translate($language, 'apprst.copy')}
							</button>
						</div>
					</div>
				{/if}

				{#if status.token_set || newToken}
					<div class="mt-3 space-y-1">
						<p class="text-xs text-gray-400">{translate($language, 'apprst.tokenExample')}</p>
						<div class="flex items-start gap-2">
							<pre class="min-w-0 flex-1 overflow-x-auto rounded-md bg-gray-950 px-3 py-2 font-mono text-xs text-gray-200">{curlExample}</pre>
							<button type="button" onclick={() => copy('curl', curlExample)} class="cursor-pointer rounded-md border border-gray-600 px-2.5 py-1.5 text-xs text-gray-200 hover:bg-gray-700">
								{copied === 'curl' ? translate($language, 'apprst.copied') : translate($language, 'apprst.copy')}
							</button>
						</div>
					</div>
				{/if}

				{#if canUpdate}
					<div class="mt-3 flex flex-wrap items-center gap-2 text-sm">
						{#if confirm}
							<span class="text-gray-300">{translate($language, confirm === 'revoke' ? 'apprst.tokenRevokeConfirm' : 'apprst.tokenRegenerateConfirm')}</span>
							<button type="button" onclick={confirm === 'revoke' ? revokeToken : generateToken} disabled={tokenBusy} class="cursor-pointer rounded-lg bg-red-600 px-3 py-1.5 font-semibold text-white transition hover:bg-red-700 disabled:opacity-50">{translate($language, 'apprst.yes')}</button>
							<button type="button" onclick={() => (confirm = '')} class="cursor-pointer px-2 py-1.5 text-gray-300">{translate($language, 'apprst.cancel')}</button>
						{:else if status.token_set}
							<button type="button" onclick={() => (confirm = 'regenerate')} disabled={tokenBusy} class="cursor-pointer rounded-lg border border-gray-600 bg-gray-700 px-3 py-1.5 text-gray-200 transition hover:bg-gray-600 disabled:opacity-50">{translate($language, 'apprst.tokenRegenerate')}</button>
							<button type="button" onclick={() => (confirm = 'revoke')} disabled={tokenBusy} class="cursor-pointer rounded-lg border border-red-700 bg-red-900/30 px-3 py-1.5 text-red-300 transition hover:bg-red-900/50 disabled:opacity-50">{translate($language, 'apprst.tokenRevoke')}</button>
						{:else}
							<button type="button" onclick={generateToken} disabled={tokenBusy} class="cursor-pointer rounded-lg bg-blue-600 px-3 py-1.5 font-semibold text-white transition hover:bg-blue-700 disabled:opacity-50">{translate($language, 'apprst.tokenGenerate')}</button>
						{/if}
					</div>
				{/if}
			</div>

			<p class="text-xs text-gray-500">{translate($language, 'apprst.logged')}</p>
		</div>
	{/if}
</section>
