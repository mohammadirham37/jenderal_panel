<script lang="ts">
	import Modal from '#lib/components/Modal.svelte';
	import { api } from '#lib/api.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	// Changes a website's primary domain (internal/website/rename.go). The old
	// domain is removed completely; files and the system user stay.
	interface Props {
		websiteID: string;
		currentDomain: string;
		sslEnabled?: boolean;
		onclose: () => void;
		onchanged: (domain: string) => void;
	}

	let { websiteID, currentDomain, sslEnabled = false, onclose, onchanged }: Props = $props();

	const t = (key: string) => translate($language, key);
	const fill = (key: string, domain: string) => t(key).replaceAll('{old}', currentDomain).replaceAll('{new}', domain || '…');

	let newDomain = $state('');
	let understood = $state(false);
	let saving = $state(false);
	let error = $state('');

	const normalized = $derived(newDomain.trim().toLowerCase().replace(/\.$/, ''));
	const domainPattern = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/;
	const valid = $derived(domainPattern.test(normalized) && normalized !== currentDomain);

	async function submit() {
		if (!valid || !understood || saving) return;
		saving = true;
		error = '';
		try {
			const res = await api.put<{ website: { domain: string }; ssl_requested: boolean }>(
				`/api/v1/websites/${encodeURIComponent(websiteID)}/domain`,
				{ domain: normalized }
			);
			toast.success(fill(res.ssl_requested ? 'wdom.doneSSL' : 'wdom.done', res.website.domain));
			onchanged(res.website.domain);
		} catch (err) {
			error = err instanceof Error ? err.message : t('wdom.failed');
		} finally {
			saving = false;
		}
	}
</script>

<Modal title={t('wdom.title')} {onclose} busy={saving} size="lg" closeLabel={t('wdom.cancel')}>
	<div class="space-y-4">
		<div>
			<p class="text-xs text-gray-400">{t('wdom.current')}</p>
			<p class="font-mono text-sm text-white">{currentDomain}</p>
		</div>
		<label class="block">
			<span class="text-xs text-gray-400">{t('wdom.newLabel')}</span>
			<input
				type="text"
				bind:value={newDomain}
				placeholder="example.com"
				autocomplete="off"
				spellcheck="false"
				disabled={saving}
				onkeydown={(e) => { if (e.key === 'Enter') submit(); }}
				class="mt-1 w-full rounded-lg border border-gray-600 bg-gray-900 px-3 py-2 font-mono text-sm text-white focus:border-blue-500 focus:outline-none"
			/>
			{#if normalized && !valid}
				<span class="mt-1 block text-xs text-red-400">{normalized === currentDomain ? t('wdom.same') : t('wdom.invalid')}</span>
			{/if}
		</label>

		<div class="rounded-lg border border-gray-700 bg-gray-900/50 p-3">
			<p class="mb-2 text-xs font-semibold uppercase tracking-wider text-gray-400">{t('wdom.whatHappens')}</p>
			<ul class="list-disc space-y-1.5 pl-4 text-xs leading-relaxed text-gray-300">
				<li>{fill('wdom.step.vhost', normalized)}</li>
				<li>{fill('wdom.step.old', normalized)}</li>
				<li>{fill(sslEnabled ? 'wdom.step.sslAuto' : 'wdom.step.sslNone', normalized)}</li>
				<li>{t('wdom.step.files')}</li>
				<li>{t('wdom.step.others')}</li>
			</ul>
		</div>

		<div class="rounded-lg border border-yellow-700/50 bg-yellow-900/20 p-3 text-xs leading-relaxed text-yellow-200">
			<p class="font-semibold">{t('wdom.beforeTitle')}</p>
			<ul class="mt-1 list-disc space-y-1 pl-4">
				<li>{fill('wdom.before.dns', normalized)}</li>
				<li>{fill('wdom.before.app', normalized)}</li>
			</ul>
		</div>

		<label class="flex cursor-pointer items-start gap-2 text-sm text-gray-200">
			<input type="checkbox" bind:checked={understood} disabled={saving} class="mt-0.5" />
			<span>{fill('wdom.understand', normalized)}</span>
		</label>

		{#if error}
			<div class="whitespace-pre-wrap rounded-lg border border-red-700 bg-red-900/30 p-3 text-xs text-red-300">{error}</div>
		{/if}
	</div>
	{#snippet footer()}
		<button type="button" onclick={onclose} disabled={saving}
			class="cursor-pointer rounded-lg border border-gray-600 bg-gray-700 px-4 py-2 text-sm text-gray-200 transition hover:bg-gray-600 disabled:opacity-50">
			{t('wdom.cancel')}
		</button>
		<button type="button" onclick={submit} disabled={!valid || !understood || saving}
			class="cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50">
			{saving ? t('wdom.saving') : t('wdom.submit')}
		</button>
	{/snippet}
</Modal>
