<script lang="ts">
	import { language, translate } from '#lib/stores/language.js';

	// Plain-language explanation of how a Go site works, shown on the App and
	// Deployment tabs so users know what each button does before using it.
	interface Props {
		variant: 'app' | 'deployment';
		/** go-binary sites upload a prebuilt binary; nothing is compiled. */
		binary?: boolean;
	}

	let { variant, binary = false }: Props = $props();

	const t = (key: string) => translate($language, key);

	const appItems = $derived(
		binary
			? ['goguide.app.how', 'goguide.app.startStop', 'goguide.app.restart', 'goguide.app.binary', 'goguide.app.port', 'goguide.app.env', 'goguide.app.trouble']
			: ['goguide.app.how', 'goguide.app.startStop', 'goguide.app.restart', 'goguide.app.build', 'goguide.app.commands', 'goguide.app.port', 'goguide.app.env', 'goguide.app.trouble']
	);
	const deployItems = $derived(
		binary
			? ['goguide.deploy.binaryFlow', 'goguide.deploy.binaryRestart', 'goguide.deploy.history']
			: ['goguide.deploy.flow', 'goguide.deploy.autoOn', 'goguide.deploy.autoOff', 'goguide.deploy.manual', 'goguide.deploy.cache', 'goguide.deploy.history']
	);
	const items = $derived(variant === 'app' ? appItems : deployItems);
</script>

<details class="group rounded-xl border border-blue-800/50 bg-blue-950/20" open>
	<summary class="flex cursor-pointer list-none items-center justify-between gap-2 px-4 py-3 text-sm font-semibold text-blue-200 [&::-webkit-details-marker]:hidden">
		<span class="flex items-center gap-2">
			<svg class="h-4 w-4 shrink-0" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="2" aria-hidden="true">
				<path stroke-linecap="round" stroke-linejoin="round" d="m11.25 11.25.041-.02a.75.75 0 0 1 1.063.852l-.708 2.836a.75.75 0 0 0 1.063.853l.041-.021M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Zm-9-3.75h.008v.008H12V8.25Z" />
			</svg>
			{t(variant === 'app' ? 'goguide.app.title' : 'goguide.deploy.title')}
		</span>
		<svg class="h-4 w-4 shrink-0 transition group-open:rotate-180" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="2" aria-hidden="true">
			<path stroke-linecap="round" stroke-linejoin="round" d="m19.5 8.25-7.5 7.5-7.5-7.5" />
		</svg>
	</summary>
	<ol class="space-y-2 border-t border-blue-800/40 px-4 py-3 text-xs leading-relaxed text-gray-300">
		{#each items as key, i (key)}
			<li class="flex gap-2.5">
				<span class="mt-px flex h-4.5 w-4.5 shrink-0 items-center justify-center rounded-full bg-blue-900/60 text-[10px] font-semibold text-blue-200">{i + 1}</span>
				<span>
					<strong class="text-gray-100">{t(key + '.title')}</strong>
					— {t(key + '.desc')}
				</span>
			</li>
		{/each}
	</ol>
</details>
