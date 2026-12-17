<script lang="ts">
	import { api } from '#lib/api.js';
	import { toast } from '#lib/stores/toast.js';
	import { language, translate } from '#lib/stores/language.js';

	// Owner-editable nginx rules (internal/website/customrules.go): added to
	// this site's HTTP and HTTPS server blocks after validation.
	interface Props {
		websiteID: string;
		canEdit?: boolean;
		/** Called after a save so the raw vhost view can refresh. */
		onsaved?: () => void;
	}

	let { websiteID, canEdit = false, onsaved }: Props = $props();

	type View = {
		content: string;
		updated_at?: string;
		allowed_directives: string[];
		home: string;
		upstreams: string[];
		fastcgi_socket?: string;
	};

	const t = (key: string) => translate($language, key);

	let view = $state<View | null>(null);
	let content = $state('');
	let loading = $state(true);
	let saving = $state(false);
	let error = $state('');
	let showAllowed = $state(false);

	const dirty = $derived(!!view && content !== view.content);

	const example = `# Cache images and CSS/JS for 30 days
location ~* \\.(jpg|jpeg|png|webp|svg|css|js)$ {
    expires 30d;
    access_log off;
}

# Redirect an old URL
location = /old-page {
    return 301 /new-page;
}

# Allow bigger uploads
client_max_body_size 64m;`;

	async function load() {
		loading = true;
		error = '';
		try {
			const v = await api.get<View>(`/api/v1/websites/${encodeURIComponent(websiteID)}/nginx-custom`);
			view = v;
			content = v.content;
		} catch (err) {
			error = err instanceof Error ? err.message : t('wnc.loadFailed');
		} finally {
			loading = false;
		}
	}

	async function save() {
		if (!canEdit || saving) return;
		saving = true;
		error = '';
		try {
			const v = await api.put<View>(`/api/v1/websites/${encodeURIComponent(websiteID)}/nginx-custom`, { content });
			view = v;
			content = v.content;
			toast.success(t(v.content ? 'wnc.saved' : 'wnc.cleared'));
			onsaved?.();
		} catch (err) {
			error = err instanceof Error ? err.message : t('wnc.saveFailed');
		} finally {
			saving = false;
		}
	}

	$effect(() => {
		if (websiteID) load();
	});
</script>

<div class="rounded-lg border border-gray-700 bg-gray-800 p-5">
	<h3 class="text-lg font-semibold text-white">{t('wnc.title')}</h3>
	<p class="mt-1 text-sm text-gray-400">{t('wnc.desc')}</p>

	{#if loading}
		<div class="mt-4 h-40 animate-pulse rounded bg-gray-700/40"></div>
	{:else}
		<details class="mt-3 rounded-lg border border-blue-800/50 bg-blue-950/20 text-xs text-gray-300">
			<summary class="cursor-pointer px-3 py-2 font-semibold text-blue-200">{t('wnc.howTitle')}</summary>
			<ul class="list-disc space-y-1 border-t border-blue-800/40 py-2 pl-7 pr-3 leading-relaxed">
				<li>{t('wnc.how.where')}</li>
				<li>{t('wnc.how.safe')}</li>
				<li>{t('wnc.how.paths').replace('{home}', view?.home ?? '')}</li>
				<li>
					{t('wnc.how.proxy')}
					<span class="font-mono text-gray-100">{view?.upstreams.length ? view.upstreams.join(', ') : t('wnc.none')}</span>
					{#if view?.fastcgi_socket}· <span class="font-mono text-gray-100">fastcgi_pass unix:{view.fastcgi_socket}</span>{/if}
				</li>
				<li>{t('wnc.how.check')}</li>
				<li>
					<button type="button" onclick={() => (showAllowed = !showAllowed)} class="cursor-pointer text-blue-300 hover:underline">
						{showAllowed ? t('wnc.hideAllowed') : t('wnc.showAllowed')}
					</button>
					{#if showAllowed && view}
						<p class="mt-1 font-mono text-[11px] leading-relaxed text-gray-400">{view.allowed_directives.join(', ')}</p>
					{/if}
				</li>
			</ul>
		</details>

		<textarea
			bind:value={content}
			rows={14}
			readonly={!canEdit}
			spellcheck="false"
			placeholder={example}
			class="mt-3 w-full resize-y rounded border border-gray-700 bg-gray-950 p-3 font-mono text-sm text-gray-300 placeholder-gray-600 focus:outline-none focus:ring-2 focus:ring-blue-500 {canEdit ? '' : 'opacity-80'}"
		></textarea>

		{#if error}
			<pre class="mt-2 whitespace-pre-wrap rounded-lg border border-red-700 bg-red-900/30 p-3 font-mono text-xs text-red-300">{error}</pre>
		{/if}

		{#if canEdit}
			<div class="mt-2 flex flex-wrap items-center gap-2">
				<button type="button" onclick={save} disabled={saving || !dirty}
					class="cursor-pointer rounded bg-blue-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50">
					{saving ? t('wnc.saving') : t('wnc.save')}
				</button>
				{#if dirty}
					<button type="button" onclick={() => (content = view?.content ?? '')} disabled={saving}
						class="cursor-pointer rounded bg-gray-700 px-4 py-2 text-sm text-gray-300 transition hover:bg-gray-600">
						{t('wnc.discard')}
					</button>
				{/if}
				{#if !content.trim()}
					<button type="button" onclick={() => (content = example)} class="cursor-pointer text-xs text-blue-300 hover:underline">
						{t('wnc.useExample')}
					</button>
				{/if}
				{#if view?.updated_at}
					<span class="ml-auto text-xs text-gray-500">{t('wnc.updated')} {new Date(view.updated_at).toLocaleString()}</span>
				{/if}
			</div>
		{/if}
	{/if}
</div>
