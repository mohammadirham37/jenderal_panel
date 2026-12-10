<script lang="ts">
	import Modal from '#lib/components/Modal.svelte';
	import { language, translate } from '#lib/stores/language.js';

	// Confirmation before an app site is rebuilt and restarted: the build
	// replaces the running binary and the restart briefly drops requests, so
	// it must never run from a single accidental click.
	interface Props {
		domain?: string;
		buildCommand?: string;
		/** Prebuilt binary (go-binary): only a restart, no build. */
		restartOnly?: boolean;
		busy?: boolean;
		onconfirm: () => void;
		oncancel: () => void;
	}

	let { domain = '', buildCommand = '', restartOnly = false, busy = false, onconfirm, oncancel }: Props = $props();

	const t = (key: string) => translate($language, key);
</script>

<Modal
	title={t(restartOnly ? 'buildconfirm.titleRestart' : 'buildconfirm.title')}
	onclose={oncancel}
	{busy}
	closeLabel={t('buildconfirm.cancel')}
>
	<p class="text-sm text-gray-300">
		{t(restartOnly ? 'buildconfirm.descRestart' : 'buildconfirm.desc')}
		{#if domain}<span class="font-mono text-white">{domain}</span>{/if}
	</p>
	{#if !restartOnly && buildCommand}
		<p class="mt-3 text-xs font-medium uppercase tracking-wider text-gray-400">{t('buildconfirm.command')}</p>
		<pre class="mt-1 overflow-x-auto rounded-lg border border-gray-700 bg-gray-900 p-2.5 font-mono text-xs text-green-400">{buildCommand}</pre>
	{/if}
	<p class="mt-3 rounded-lg border border-yellow-700/50 bg-yellow-900/20 px-3 py-2 text-xs text-yellow-200">
		{t('buildconfirm.warn')}
	</p>
	{#snippet footer()}
		<button
			type="button"
			onclick={oncancel}
			disabled={busy}
			class="cursor-pointer rounded-lg border border-gray-600 bg-gray-700 px-4 py-2 text-sm text-gray-200 transition hover:bg-gray-600 disabled:opacity-50"
		>
			{t('buildconfirm.cancel')}
		</button>
		<button
			type="button"
			onclick={onconfirm}
			disabled={busy}
			class="cursor-pointer rounded-lg bg-green-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-green-700 disabled:opacity-50"
		>
			{busy ? t('buildconfirm.starting') : t(restartOnly ? 'buildconfirm.confirmRestart' : 'buildconfirm.confirm')}
		</button>
	{/snippet}
</Modal>
