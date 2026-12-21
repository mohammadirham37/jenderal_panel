<script lang="ts">
	import { onMount, onDestroy } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api, getCSRFToken } from '#lib/api.js';
	import TaskProgress from '#lib/components/TaskProgress.svelte';
	import WebsiteSslSection from '#lib/components/WebsiteSslSection.svelte';
	import WebsiteFilesSection from '#lib/components/WebsiteFilesSection.svelte';
	import TerminalConsole from '#lib/components/TerminalConsole.svelte';
	import WebsiteQueueSection from '#lib/components/WebsiteQueueSection.svelte';
	import WebsiteCronSection from '#lib/components/WebsiteCronSection.svelte';
	import WebsiteWpToolkitSection from '#lib/components/WebsiteWpToolkitSection.svelte';
	import WebsitePhpSettingsSection from '#lib/components/WebsitePhpSettingsSection.svelte';
	import WebsiteFpmPoolSection from '#lib/components/WebsiteFpmPoolSection.svelte';
	import DependencyAuditPanel from '#lib/components/DependencyAuditPanel.svelte';
	import WebsiteAppSection from '#lib/components/WebsiteAppSection.svelte';
	import WebsiteGoBuildSection from '#lib/components/WebsiteGoBuildSection.svelte';
	import WebsiteAppRestartAccess from '#lib/components/WebsiteAppRestartAccess.svelte';
	import WebsiteDeployWebhook from '#lib/components/WebsiteDeployWebhook.svelte';
	import WebsiteDiagnosticsSection from '#lib/components/WebsiteDiagnosticsSection.svelte';
	import WebsiteBandwidthSection from '#lib/components/WebsiteBandwidthSection.svelte';
	import { permissions, roles, user as authUser } from '#lib/stores/auth.js';
	import { hasPermission } from '#lib/stores/auth.js';
	import { language, translate } from '#lib/stores/language.js';
	import { applyEnvValues, parseEnvFile } from '#lib/env-file.js';
	import { appTypeUsesPHP, formatBytes } from '#lib/website-list.js';
	import { nodeRuntimeState } from '#lib/node-runtimes.js';
	import Modal from '#lib/components/Modal.svelte';
	import WebsiteChangeDomainModal from '#lib/components/WebsiteChangeDomainModal.svelte';
	import WebsiteNginxCustomRules from '#lib/components/WebsiteNginxCustomRules.svelte';
	import WebsiteStackSection from '#lib/components/WebsiteStackSection.svelte';
import { toast } from '#lib/stores/toast.js';

	// ─── Interfaces ───────────────────────────────────────────────────

	interface WebsiteDomain {
		id: string;
		name: string;
		type: string;
	}

	interface Website {
		id: string;
		domain: string;
		app_type: string;
		node_version?: string;
		php_version: string;
		document_root: string;
		web_user: string;
		status: string;
		ssl_enabled: boolean;
		framework: string;
		nginx_profile?: string;
		octane_enabled?: boolean;
		octane_port?: number;
		octane_workers?: number;
		proxy_scheme?: string;
		proxy_host?: string;
		proxy_port?: number;
		error_message?: string;
		domains?: WebsiteDomain[];
		created_at: string;
		created_by?: string;
		owner_email?: string;
		git_repo?: string;
		git_branch?: string;
		deploy_webhook_enabled?: boolean;
	}

	interface CommandPreset {
		label: string;
		command: string;
		category: string;
		danger: boolean;
	}

	interface DeploymentEntry {
		id: string;
		commit_hash: string;
		repo?: string;
		branch: string;
		status: string;
		duration_ms: number;
		created_at: string;
		log?: string;
	}

	interface NodeRuntime {
		domain?: string;
		security_baseline?: string;
		vulnerable?: boolean;
		end_of_life?: boolean;
		website_id: string;
		web_user: string;
		selected_version: string;
		installed: boolean;
		installed_version: string;
		npm_version: string;
		nvm_version: string;
		nvm_state: string;
		error_message?: string;
	}

	// ─── Tabs ─────────────────────────────────────────────────────────

	const allTabs = ['Overview', 'Deployment', 'SSL', 'Commands', 'PHP Settings', 'App', 'Benchmark', 'Bandwidth', 'WP Toolkit', 'Cron Jobs', 'Files', 'Terminal', 'Logs', 'Dependencies', 'Config', 'Domains', 'Queue'] as const;
	type Tab = typeof allTabs[number];
	// Display labels are translated; the values in `allTabs` stay English (used in URLs and logic).
	const tabKeys: Record<Tab, string> = {
		Overview: 'wd.tab.overview',
		Deployment: 'wd.tab.deployment',
		SSL: 'wd.tab.ssl',
		Commands: 'wd.tab.commands',
		'PHP Settings': 'wd.tab.php_settings',
		App: 'wd.tab.app',
		Benchmark: 'wd.tab.benchmark',
		Bandwidth: 'wd.tab.bandwidth',
		'WP Toolkit': 'wd.tab.wp_toolkit',
		'Cron Jobs': 'wd.tab.cron',
		Files: 'wd.tab.files',
		Terminal: 'wd.tab.terminal',
		Logs: 'wd.tab.logs',
		Dependencies: 'wd.tab.dependencies',
		Config: 'wd.tab.config',
		Domains: 'wd.tab.domains',
		Queue: 'wd.tab.queue'
	};
	function tabFromURL(): Tab {
		const tab = new URLSearchParams(page.url.search).get('tab');
		return (allTabs as readonly string[]).includes(tab ?? '') ? (tab as Tab) : 'Overview';
	}
	// WordPress uploaded by hand onto a plain PHP site keeps app_type 'php';
	// the backend detects it so the WP Toolkit tab still shows.
	let wpDetected = $state(false);
	let wpDetectDone = $state(false);
	let wpDetectFor = '';
	$effect(() => {
		const site = website;
		if (!site || site.id === wpDetectFor) return;
		wpDetectFor = site.id;
		wpDetected = false;
		wpDetectDone = site.app_type === 'wordpress';
		if (wpDetectDone) return;
		api.get<{ wordpress: boolean }>(`/api/v1/websites/${site.id}/wp/detect`)
			.then((res) => { wpDetected = res.wordpress; })
			.catch(() => { wpDetected = false; })
			.finally(() => { wpDetectDone = true; });
	});
	// The queue tab only applies to Laravel sites (Octane/artisan workers).
	let tabs = $derived(allTabs.filter((t) =>
		(t !== 'Queue' || website?.framework === 'laravel') &&
		(t !== 'WP Toolkit' || website?.app_type === 'wordpress' || wpDetected) &&
		(t !== 'PHP Settings' || appTypeUsesPHP(website?.app_type)) &&
		(t !== 'App' || website?.app_type === 'node' || website?.app_type === 'go' || website?.app_type === 'python' || website?.app_type === 'deno' || website?.app_type === 'bun')
	));
	$effect(() => {
		if (website && activeTab === 'Queue' && website.framework !== 'laravel') {
			activeTab = 'Overview';
		}
		if (website && wpDetectDone && activeTab === 'WP Toolkit' && website.app_type !== 'wordpress' && !wpDetected) {
			activeTab = 'Overview';
		}
		if (website && activeTab === 'PHP Settings' && !appTypeUsesPHP(website.app_type)) {
			activeTab = 'Overview';
		}
		if (website && activeTab === 'App' && ['node','go','python','deno','bun'].indexOf(website.app_type) === -1) {
			activeTab = 'Overview';
		}
	});

	let activeTab = $state<Tab>(tabFromURL());

	function setActiveTab(tab: Tab) {
		activeTab = tab;
		// Keep the tab in the URL so a refresh reopens the same tab.
		const url = new URL(page.url.href);
		url.searchParams.set('tab', tab);
		void goto(url, { shallow: true, replace: true, state: page.state });
	}

	// ─── Core State ───────────────────────────────────────────────────

	let website = $state<Website | null>(null);
	let loading = $state(true);
	let error = $state('');

	// ─── Overview ─────────────────────────────────────────────────────

	const pendingStatuses = ['pending', 'installing', 'configuring', 'validating'];

	// Node.js runtime (moved from the Node.js page)
	let nodeRuntime = $state<NodeRuntime | null>(null);
	let nodeRuntimeChoice = $state('24');
	let nodeRuntimeLoading = $state(false);
	let nodeRuntimeError = $state('');
	let nodeRuntimeTaskId = $state('');
	let nodeRuntimeInitialized = $state(false);
	let nodeSwitchConfirm = $state(false);
	let nodeRemoveConfirm = $state(false);
	// Node websites run their app on this runtime, so it cannot be removed.
	let canRemoveNode = $derived(!!nodeRuntime?.selected_version && website?.app_type !== 'node' && website?.app_type !== 'nodejs');
	// Node 20 is end of life: only offered while a site still uses it.
	let nodeVersionOptions = $derived(nodeRuntime?.selected_version === '20' ? ['24', '22', '20'] : ['24', '22']);
	let nodeState = $derived(nodeRuntime ? nodeRuntimeState({ ...nodeRuntime, domain: nodeRuntime.domain ?? '' }) : 'none');
	let nodeAction = $derived.by(() => {
		if (!nodeRuntime?.selected_version || !nodeRuntime.installed) return 'install';
		return nodeRuntimeChoice === nodeRuntime.selected_version ? 'update' : 'switch';
	});

	function requestNodeRuntime() {
		if (nodeAction === 'switch') nodeSwitchConfirm = true;
		else void installNodeRuntime();
	}

	// Laravel Octane (FrankenPHP)
	interface OctaneStatus {
		enabled: boolean;
		running: boolean;
		port: number;
		admin_port: number;
		workers: number;
		unit: string;
		frankenphp_version: string;
		state?: string;
		sub_state?: string;
		recent_logs?: string[];
		served_by?: string;
	}
	let octane = $state<OctaneStatus | null>(null);
	let octaneLoading = $state(false);
	let octaneBusy = $state(false);
	let octaneTaskId = $state('');
	let octaneWorkersChoice = $state('4');
	let octaneInitialized = $state(false);

	// Document root editing
	let siteProtection = $state<{ waf: boolean; dos: boolean; excluded_rules?: string[] } | null>(null);
	let protectionLoaded = $state(false);
	let protectionBusy = $state('');

	// Per-site WAF/DoS toggles are website-scoped (ownership enforced by the
	// backend scope middleware), so website-level update permission suffices.
	const canManageProtection = $derived(hasPermission($permissions, 'websites.update'));

	async function loadSiteProtection() {
		if (!website || !canManageProtection) return;
		try {
			siteProtection = await api.get<{ waf: boolean; dos: boolean; excluded_rules?: string[] }>(`/api/v1/security/waf/sites/${website.id}`);
		} catch { siteProtection = null; }
		if (siteProtection?.waf || siteProtection?.dos) void loadProtectionReport();
	}

	// Activity report for the enabled protections, read from the site's
	// nginx error log (last 24 hours).
	interface ProtectionEvent { time: string; kind: 'waf_blocked' | 'waf_detected' | 'dos_limited'; ip: string; request: string; rule_id?: string; message?: string }
	interface ProtectionReport {
		hours: number; log_available: boolean; waf_blocked: number; waf_detected: number; dos_limited: number;
		top_rules: { key: string; label?: string; count: number }[]; top_ips: { key: string; count: number }[];
		recent: ProtectionEvent[];
	}
	let protectionReport = $state<ProtectionReport | null>(null);
	let protectionReportLoading = $state(false);
	let protectionReportOpen = $state(false);

	async function loadProtectionReport() {
		if (!website || protectionReportLoading) return;
		protectionReportLoading = true;
		try {
			protectionReport = await api.get<ProtectionReport>(`/api/v1/websites/${website.id}/protection-report?hours=24`);
		} catch {
			protectionReport = null;
		} finally {
			protectionReportLoading = false;
		}
	}

	async function toggleSiteProtection(kind: 'waf' | 'dos') {
		if (!website || !siteProtection || protectionBusy) return;
		protectionBusy = kind;
		try {
			siteProtection = await api.put<{ waf: boolean; dos: boolean; excluded_rules?: string[] }>(`/api/v1/security/waf/sites/${website.id}`, {
				[kind]: !siteProtection[kind]
			});
			toast.success(translate($language, kind === 'waf' ? 'wd.prot.wafToggled' : 'wd.prot.dosToggled').replace('{state}', translate($language, siteProtection[kind] ? 'wd.on' : 'wd.off')));
			if (siteProtection.waf || siteProtection.dos) void loadProtectionReport();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.prot.failed'));
		} finally {
			protectionBusy = '';
		}
	}

	// Per-site WAF rule exclusions for false positives (e.g. OAuth callbacks
	// tripping CRS 931130).
	let ruleToExclude = $state('');
	let rulesBusy = $state(false);

	async function setExcludedRules(rules: string[]) {
		if (!website || rulesBusy) return;
		rulesBusy = true;
		try {
			siteProtection = await api.put<{ waf: boolean; dos: boolean; excluded_rules?: string[] }>(`/api/v1/security/waf/sites/${website.id}`, {
				excluded_rules: rules
			});
			ruleToExclude = '';
			toast.success(translate($language, 'wd.prot.rules_saved'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.prot.failed'));
		} finally {
			rulesBusy = false;
		}
	}

	// CRS anomaly-score rules (949xxx/959xxx/980xxx) never name the cause;
	// excluding one would switch WAF blocking off (the backend refuses it).
	function isScoringRule(id: string): boolean {
		return /^(949|959|980)/.test(id);
	}

	function excludeRule(id: string) {
		const current = siteProtection?.excluded_rules ?? [];
		const clean = id.trim();
		if (!clean || current.includes(clean)) return;
		void setExcludedRules([...current, clean]);
	}

	function includeRule(id: string) {
		void setExcludedRules((siteProtection?.excluded_rules ?? []).filter((r) => r !== id));
	}

	let docRootEditing = $state(false);
	let docRootValue = $state('');
	let docRootBusy = $state(false);

	function openDocRootEdit() {
		docRootValue = website?.document_root ?? '';
		docRootEditing = true;
	}

	async function saveDocRoot() {
		if (!website || docRootBusy) return;
		docRootBusy = true;
		try {
			await api.put(`/api/v1/websites/${website.id}`, { document_root: docRootValue });
			toast.success(translate($language, 'wd.docroot_saved'));
			docRootEditing = false;
			await loadWebsite();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.docroot_failed'));
		} finally {
			docRootBusy = false;
		}
	}

	let phpEditing = $state(false);
	let phpValue = $state('');
	let phpOptions = $state<string[]>([]);
	let phpBusy = $state(false);

	async function openPhpEdit() {
		if (!website) return;
		phpValue = website.php_version ?? '';
		phpOptions = phpValue ? [phpValue] : [];
		phpEditing = true;
		try {
			const opts = await api.get<{ php_versions: { version: string; installed: boolean }[] }>('/api/v1/websites/options');
			const installed = (opts.php_versions ?? []).filter((runtime) => runtime.installed).map((runtime) => runtime.version);
			phpOptions = phpValue && !installed.includes(phpValue) ? [phpValue, ...installed] : installed;
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.phpver_failed'));
			phpEditing = false;
		}
	}

	async function savePhpVersion() {
		if (!website || phpBusy) return;
		phpBusy = true;
		try {
			await api.put(`/api/v1/websites/${website.id}`, { php_version: phpValue });
			toast.success(translate($language, 'wd.phpver_saved'));
			phpEditing = false;
			await loadWebsite();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.phpver_failed'));
		} finally {
			phpBusy = false;
		}
	}
	let canManageServices = $derived(hasPermission($permissions, 'services.manage'));
	let canUpdateWebsite = $derived(hasPermission($permissions, 'websites.update'));
	// Editing the raw vhost is admin-only: nginx loads it as root.
	let isAdmin = $derived($roles.some((r) => r.name === 'admin'));

	// ─── Benchmark ────────────────────────────────────────────────────
	interface BenchmarkLatency {
		avg: number; min: number; p50: number; p90: number; p95: number; p99: number; max: number;
	}
	interface BenchmarkResult {
		target: string;
		duration_seconds: number;
		total_requests: number;
		ok_requests: number;
		failed_requests: number;
		requests_per_second: number;
		status_counts: Record<string, number>;
		latency_ms: BenchmarkLatency;
		errors?: Record<string, number>;
	}
	const RESULT_MARKER = '##RESULT_JSON## ';
	let benchmarkTaskId = $state('');
	let benchmarkStarting = $state(false);
	let benchmarkResult = $state<BenchmarkResult | null>(null);
	let benchmarkDuration = $state(10);
	let benchmarkConcurrency = $state(10);
	let benchmarkPath = $state('/');
	let showBenchmarkHelp = $state(false);

	async function startBenchmark() {
		if (!website || benchmarkStarting || benchmarkTaskId) return;
		benchmarkStarting = true;
		benchmarkResult = null;
		try {
			const result = await api.post<{ task_id: string }>(`/api/v1/websites/${website.id}/benchmark`, {
				duration_seconds: benchmarkDuration,
				concurrency: benchmarkConcurrency,
				path: benchmarkPath.trim() || '/'
			});
			benchmarkTaskId = result.task_id || '';
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.bm.start_failed'));
		} finally {
			benchmarkStarting = false;
		}
	}

	async function loadBenchmarkResult() {
		if (!benchmarkTaskId) return;
		try {
			const task = await api.get<{ status: string; output: string }>(`/api/v1/tasks/${benchmarkTaskId}`);
			if (task.status === 'completed' && task.output) {
				const marker = task.output.indexOf(RESULT_MARKER);
				if (marker !== -1) {
					benchmarkResult = JSON.parse(task.output.slice(marker + RESULT_MARKER.length));
				}
			}
		} catch {
			// Task not fetched this round; TaskProgress keeps showing state.
		}
	}

	$effect(() => {
		if (activeTab === 'Benchmark' && benchmarkTaskId) {
			void loadBenchmarkResult();
		}
	});


	async function loadOctaneStatus() {
		if (!website) return;
		octaneLoading = true;
		try {
			octane = await api.get<OctaneStatus>(`/api/v1/websites/${website.id}/octane`);
			if (octane) octaneWorkersChoice = String(octane.workers || 4);
		} catch {
			octane = null;
		} finally {
			octaneLoading = false;
		}
	}

	async function enableOctane() {
		if (!website || octaneBusy) return;
		octaneBusy = true;
		
		try {
			const result = await api.post<{ task_id: string }>(`/api/v1/websites/${website.id}/octane/enable`);
			octaneTaskId = result.task_id || '';
			toast.success(translate($language, 'wd.octane.install_started'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.octane.enable_failed'));
		} finally {
			octaneBusy = false;
		}
	}

	async function disableOctane() {
		if (!website || octaneBusy) return;
		if (!confirm(translate($language, 'wd.octane.disable_confirm'))) return;
		octaneBusy = true;
		
		try {
			await api.post(`/api/v1/websites/${website.id}/octane/disable`);
			toast.success(translate($language, 'wd.octane.disabled_success'));
			await loadOctaneStatus();
			await loadWebsite();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.octane.disable_failed'));
		} finally {
			octaneBusy = false;
		}
	}

	async function startOctane() {
		if (!website || octaneBusy || octaneTaskId) return;
		octaneBusy = true;

		try {
			const result = await api.post<{ task_id: string }>(`/api/v1/websites/${website.id}/octane/start`, {});
			octaneTaskId = result.task_id || '';
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.octane.start_failed'));
			octaneBusy = false;
		}
		// octaneBusy stays true while the task runs; onComplete clears it.
	}

	async function octaneAction(action: 'stop' | 'restart') {
		if (!website || octaneBusy) return;
		octaneBusy = true;

		try {
			await api.post(`/api/v1/websites/${website.id}/octane/${action}`);
			await loadOctaneStatus();
		} catch (err) {
			const failedKeys = { stop: 'wd.octane.stop_failed', restart: 'wd.octane.restart_failed' } as const;
			toast.error(err instanceof Error ? err.message : translate($language, failedKeys[action]));
		} finally {
			octaneBusy = false;
		}
	}

	async function reloadOctane() {
		if (!website || octaneBusy) return;
		octaneBusy = true;
		
		try {
			const result = await api.post<{ task_id: string }>(`/api/v1/websites/${website.id}/octane/reload`);
			octaneTaskId = result.task_id || '';
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.octane.reload_failed'));
		} finally {
			octaneBusy = false;
		}
	}

	async function saveOctaneWorkers() {
		if (!website || octaneBusy) return;
		octaneBusy = true;
		
		try {
			await api.put(`/api/v1/websites/${website.id}/octane/workers`, { workers: Number(octaneWorkersChoice) });
			toast.success(translate($language, 'wd.octane.workers_saved'));
			await loadOctaneStatus();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.octane.workers_save_failed'));
		} finally {
			octaneBusy = false;
		}
	}

	let canInstallFrankenphp = $derived(hasPermission($permissions, 'services.manage'));

	async function installFrankenphp() {
		if (octaneTaskId) return;
		
		try {
			const result = await api.post<{ task_id: string }>('/api/v1/frankenphp/install');
			octaneTaskId = result.task_id || '';
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.frankenphp.install_start_failed'));
		}
	}

	// ─── Manual SSH ───────────────────────────────────────────────────
	// SSH logins use the owner's panel account (internal/sshaccount), never
	// the nologin site account. The port comes from the server SSH settings
	// when the viewer may read them.
	let sshPort = $state<number | null>(null);
	const sshLoginCommand = $derived.by(() => {
		const me = $authUser;
		if (!me || !me.ssh_enabled || !website || website.created_by !== me.id) return '';
		const host = typeof window !== 'undefined' ? window.location.hostname : 'localhost';
		return `ssh ${me.username}@${host}` + (sshPort && sshPort !== 22 ? ` -p ${sshPort}` : '');
	});
	async function loadSSHPort() {
		if (!hasPermission($permissions, 'ssh.view')) return;
		try {
			const status = await api.get<{ current_port: number }>('/api/v1/ssh/port');
			sshPort = status.current_port || null;
		} catch {
			sshPort = null;
		}
	}

	// ─── Deployment ───────────────────────────────────────────────────

	let gitProvider = $state<'github' | 'gitlab' | 'bitbucket' | 'custom'>('github');
	let repoUrl = $state('');
	let repoBranch = $state('main');
	let repoVisibility = $state<'public' | 'private'>('public');

	let deployKey = $state('');
	let deployKeyLoading = $state(false);
	let deployKeyError = $state('');
	let deployKeyCopied = $state(false);

	let deploying = $state(false);

	let uploadDeployFile = $state<HTMLInputElement>();
	let uploadDeployTaskId = $state('');
	let uploadingDeploy = $state(false);
	let repairingLayout = $state(false);
	let repairingSSHAccess = $state(false);

	let deployments = $state<DeploymentEntry[]>([]);
	let deploymentsLoading = $state(false);
	let deploymentsError = $state('');
	let deploymentsPollTimer: ReturnType<typeof setInterval> | null = null;
	let autoExpandedDeployment = $state('');
	let expandedDeploymentId = $state<string | null>(null);

	let deploymentTabInitialized = $state(false);
	// Loaded by WebsiteGoBuildSection; null until known.
	let goAutoBuild = $state<boolean | null>(null);

	// ─── Commands ─────────────────────────────────────────────────────

	let commandPresets = $state<CommandPreset[]>([]);
	let commandsLoading = $state(false);
	let commandsError = $state('');
	let commandTaskId = $state('');
	let showCommandModal = $state(false);
	let commandsInitialized = $state(false);
	let pendingCommand = $state<CommandPreset | null>(null);
	let commandConfirmBusy = $state(false);

	// ─── Laravel .env ──────────────────────────────────────────────────

	let envLoading = $state(false);
	let envExists = $state(false);
	let envRaw = $state('');
	let envMode = $state<'values' | 'raw'>('values');
	let envValues = $state<{ key: string; value: string }[]>([]);
	let envSaving = $state(false);
	let envError = $state('');
	let envMsg = $state('');
	let envInitialized = $state(false);

	// ─── Terminal ─────────────────────────────────────────────────────
	// Rendered by the shared TerminalConsole component; the console
	// connects while its tab is active and disconnects on leave.
	// Ownership (admin only): show the owner and allow transferring the site.
	let canManageUsers = $derived(hasPermission($permissions, 'users.update'));
	let panelUsers = $state<{ id: string; email: string }[]>([]);
	let transferTarget = $state('');
	let transferring = $state(false);
	let transferMsg = $state('');
	let transferError = $state('');

	// ─── Staging ──────────────────────────────────────────────────────
	// Clone this site into a fresh staging site: files, database (when the
	// source has one) and URL rewrites run as a background task.
	let canCloneSite = $derived(hasPermission($permissions, 'websites.create'));
	interface StagingClone {
		id: string;
		target_website_id: string;
		target_domain: string;
		status: string;
		task_id: string;
		error: string;
		created_at: string;
	}
	let stagingClones = $state<StagingClone[]>([]);
	let stagingDomain = $state('');
	let stagingCloning = $state(false);
	let stagingDefaulted = $state(false);

	function stagingStatusLabel(status: string): string {
		const keys: Record<string, string> = {
			waiting_provision: 'wd.staging.status_provisioning',
			copying: 'wd.staging.status_copying',
			completed: 'wd.staging.status_done',
			failed: 'wd.staging.status_failed'
		};
		return translate($language, keys[status] || 'wd.staging.status_provisioning');
	}

	async function loadStagingClones() {
		if (!website) return;
		try {
			stagingClones = (await api.get<StagingClone[]>(`/api/v1/websites/${website.id}/staging`)) || [];
		} catch {
			stagingClones = [];
		}
	}

	async function startStagingClone() {
		if (!website || !stagingDomain.trim() || stagingCloning) return;
		stagingCloning = true;
		try {
			await api.post(`/api/v1/websites/${website.id}/staging`, { domain: stagingDomain.trim() });
			toast.success(translate($language, 'wd.staging.started'));
			stagingDomain = '';
			await loadStagingClones();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.staging.start_failed'));
		} finally {
			stagingCloning = false;
		}
	}

	async function loadPanelUsers() {
		if (!canManageUsers || panelUsers.length > 0) return;
		try {
			panelUsers = await api.get<{ id: string; email: string }[]>('/api/v1/users');
		} catch {
			panelUsers = [];
		}
	}

	let confirmTransfer = $state(false);
	const transferTargetEmail = $derived(panelUsers.find((u) => u.id === transferTarget)?.email || '');

	async function transferOwnership() {
		if (!website || !transferTarget || transferring) return;
		confirmTransfer = false;
		transferring = true;
		transferMsg = '';
		transferError = '';
		try {
			const updated = await api.post<{ owner_email?: string }>(`/api/v1/websites/${website.id}/owner`, {
				user_id: transferTarget
			});
			website = { ...website, created_by: transferTarget, owner_email: updated.owner_email };
			transferMsg = translate($language, 'wd.ownership.transferred');
			transferTarget = '';
		} catch (err) {
			transferError = err instanceof Error ? err.message : translate($language, 'wd.ownership.transfer_failed');
		} finally {
			transferring = false;
		}
	}

	// ─── Health check ─────────────────────────────────────────────
	interface HealthCheck {
		website_id: string;
		url: string;
		expected_status: number;
		enabled: boolean;
		last_status: number;
		last_latency_ms: number;
		consecutive_failures: number;
		last_checked_at: string;
	}
	let health = $state<HealthCheck | null>(null);
	let healthURL = $state('');
	let healthExpected = $state(200);
	let healthEnabled = $state(false);
	let healthBusy = $state(false);

	async function loadHealth() {
		if (!website) return;
		try {
			const h = await api.get<HealthCheck>(`/api/v1/websites/${website.id}/health`);
			health = h;
			healthURL = h.url || `http://${website.domain}`;
			healthExpected = h.expected_status || 200;
			healthEnabled = h.enabled;
		} catch { /* optional feature */ }
	}

	async function saveHealth() {
		if (!website || healthBusy) return;
		healthBusy = true;
		try {
			health = await api.put<HealthCheck>(`/api/v1/websites/${website.id}/health`, {
				url: healthURL,
				expected_status: healthExpected,
				enabled: healthEnabled
			});
			toast.success(translate($language, 'wd.health.saved'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.health.save_failed'));
		} finally {
			healthBusy = false;
		}
	}

	async function checkHealthNow() {
		if (!website || healthBusy) return;
		healthBusy = true;
		try {
			health = await api.post<HealthCheck>(`/api/v1/websites/${website.id}/health/check`, {});
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.health.check_failed'));
		} finally {
			healthBusy = false;
		}
	}

	let terminalEndpoint = $derived.by(() => {
		if (!website) return '';
		const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
		const homeDir = `/home/${website.web_user}`;
		return `${protocol}//${location.host}/ws/terminal?web_user=${encodeURIComponent(website.web_user)}&workdir=${encodeURIComponent(homeDir)}`;
	});

	// ─── Files ────────────────────────────────────────────────────────
	// The Files tab renders WebsiteFilesSection, which owns its own state.

	// ─── Logs ─────────────────────────────────────────────────────────

	let logTab = $state<'access' | 'error' | 'octane'>('access');
	let accessLogs = $state('');
	let errorLogs = $state('');
	let octaneLogs = $state('');
	let logsLoading = $state(false);
	let logsError = $state('');
	let logsInitialized = $state(false);
	let logFiles = $state<{ name: string; size: number }[]>([]);
	let logClearTarget = $state<'' | 'access' | 'error' | 'all'>('');
	let logClearing = $state(false);
	let logsTotalSize = $derived(logFiles.reduce((sum, f) => sum + f.size, 0));
	function logSize(type: string): number {
		return logFiles.filter((f) => f.name === `${type}.log` || f.name.startsWith(`${type}.log.`) || f.name.startsWith(`${type}.log-`)).reduce((sum, f) => sum + f.size, 0);
	}

	// ─── Config ───────────────────────────────────────────────────────

	let configContent = $state('');
	let configLoading = $state(false);
	let configError = $state('');
	let configSaveMsg = $state('');
	let configInitialized = $state(false);
	let configVariant = $state<'http' | 'ssl'>('http');
	let configExists = $state(true);
	let proxyScheme = $state('http');
	let proxyHost = $state('');
	let proxyPort = $state('');
	let proxySaving = $state(false);
	let proxyMsg = $state('');
	let proxyError = $state('');

	// Nginx template engine
	let profileChoice = $state('');
	let profileSaving = $state(false);

	// Labels/descriptions are i18n keys — translate them at render time.
	const profileOptions: { value: string; label: string; description: string }[] = [
		{ value: '', label: 'wd.profile.auto.label', description: 'wd.profile.auto.desc' },
		{ value: 'php', label: 'wd.profile.php.label', description: 'wd.profile.php.desc' },
		{ value: 'laravel', label: 'wd.profile.laravel.label', description: 'wd.profile.laravel.desc' },
		{ value: 'codeigniter3', label: 'wd.profile.ci3.label', description: 'wd.profile.ci3.desc' },
		{ value: 'codeigniter4', label: 'wd.profile.ci4.label', description: 'wd.profile.ci4.desc' },
		{ value: 'static', label: 'wd.profile.static.label', description: 'wd.profile.static.desc' }
	];

	let effectiveProfileLabel = $derived.by(() => {
		if (!website) return '—';
		const effective = website.nginx_profile || deriveAutoProfile(website);
		const opt = profileOptions.find((o) => o.value === effective);
		return opt ? translate($language, opt.label) : effective;
	});

	function deriveAutoProfile(w: Website): string {
		if (w.app_type === 'static') return 'static';
		if (w.framework === 'laravel' || w.app_type === 'laravel') return 'laravel';
		return 'php';
	}

	let selectedProfileDescription = $derived.by(() => {
		const opt = profileOptions.find((o) => o.value === profileChoice);
		return opt ? translate($language, opt.description) : '';
	});

	async function applyNginxProfile() {
		if (!website || profileSaving) return;
		profileSaving = true;
		configError = '';
		configSaveMsg = '';
		try {
			await api.put(`/api/v1/websites/${website.id}/nginx-profile`, { profile: profileChoice });
			const opt = profileOptions.find((o) => o.value === profileChoice);
			configSaveMsg = profileChoice
				? translate($language, 'wd.profile.applied').replace('{name}', opt ? translate($language, opt.label) : '')
				: translate($language, 'wd.profile.reset_auto');
			await Promise.all([loadWebsite(), loadConfig()]);
		} catch (err) {
			configError = err instanceof Error ? err.message : translate($language, 'wd.profile.apply_failed');
		} finally {
			profileSaving = false;
		}
	}

	// ─── Domains ──────────────────────────────────────────────────────

	let addDomainName = $state('');
	let showChangeDomain = $state(false);
	let addDomainType = $state('alias');
	let addingDomain = $state(false);

	// ─── Helpers ──────────────────────────────────────────────────────

	function statusBadgeClass(status: string): string {
		switch (status) {
			case 'active': return 'bg-green-900 text-green-300';
			case 'pending': case 'installing': case 'configuring': case 'validating':
				return 'bg-yellow-900 text-yellow-300 animate-pulse';
			case 'failed': return 'bg-red-900 text-red-300';
			case 'suspended': case 'disabled': return 'bg-gray-700 text-gray-400';
			default: return 'bg-gray-700 text-gray-400';
		}
	}

	function domainTypeBadgeClass(type: string): string {
		switch (type) {
			case 'primary': return 'bg-blue-900 text-blue-300';
			case 'alias': return 'bg-purple-900 text-purple-300';
			case 'subdomain': return 'bg-cyan-900 text-cyan-300';
			default: return 'bg-gray-700 text-gray-400';
		}
	}

	function deployStatusBadgeClass(status: string): string {
		switch (status) {
			case 'success': case 'completed': return 'bg-green-900 text-green-300';
			case 'running': return 'bg-yellow-900 text-yellow-300 animate-pulse';
			case 'failed': return 'bg-red-900 text-red-300';
			default: return 'bg-gray-700 text-gray-400';
		}
	}

	function formatSize(bytes: number): string {
		if (bytes === 0) return '-';
		const units = ['B', 'KB', 'MB', 'GB'];
		let i = 0;
		let size = bytes;
		while (size >= 1024 && i < units.length - 1) { size /= 1024; i++; }
		return `${size.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
	}

	function formatDuration(seconds: number): string {
		if (seconds < 60) return `${seconds}s`;
		const m = Math.floor(seconds / 60);
		const s = seconds % 60;
		return `${m}m ${s}s`;
	}

	function formatDate(dateStr: string): string {
		return new Date(dateStr).toLocaleString();
	}

	const providerInstructions: Record<string, string> = {
		github: 'wd.deploy.instructions.github',
		gitlab: 'wd.deploy.instructions.gitlab',
		bitbucket: 'wd.deploy.instructions.bitbucket',
		custom: 'wd.deploy.instructions.custom'
	};

	// ─── API Calls ────────────────────────────────────────────────────

	async function loadWebsite() {
		loading = true;
		error = '';
		try {
			website = await api.get<Website>(`/api/v1/websites/${page.params.id}`);
		} catch (err) {
			error = err instanceof Error ? err.message : translate($language, 'wd.load_failed');
		} finally {
			loading = false;
		}
	}

	async function loadNodeRuntime() {
		if (!website) return;
		nodeRuntimeLoading = true;
		try {
			nodeRuntime = await api.get<NodeRuntime>(`/api/v1/websites/${website.id}/nodejs-runtime`);
			if (nodeRuntime) nodeRuntimeChoice = nodeRuntime.selected_version || '24';
			nodeRuntimeError = '';
		} catch (err) {
			nodeRuntime = null;
			nodeRuntimeError = err instanceof Error ? err.message : translate($language, 'wd.node.load_failed');
		} finally {
			nodeRuntimeLoading = false;
		}
	}

	async function removeNodeRuntime() {
		if (!website || nodeRuntimeTaskId) return;
		nodeRemoveConfirm = false;
		try {
			const result = await api.del<{ task_id: string }>(`/api/v1/websites/${website.id}/nodejs-runtime`);
			nodeRuntimeTaskId = result?.task_id || '';
		} catch (err) {
			nodeRuntimeError = err instanceof Error ? err.message : translate($language, 'wd.node.remove_failed');
		}
	}

	async function installNodeRuntime() {
		if (!website || nodeRuntimeTaskId) return;

		try {
			const result = await api.post<{ task_id: string }>(`/api/v1/websites/${website.id}/nodejs-runtime`, {
				version: nodeRuntimeChoice
			});
			nodeRuntimeTaskId = result.task_id || '';
		} catch (err) {
			nodeRuntimeError = err instanceof Error ? err.message : translate($language, 'wd.node.install_failed');
		}
	}

	// Overview actions
	async function enableWebsite() {
		if (!website) return;
		
		try {
			await api.post(`/api/v1/websites/${website.id}/enable`);
			toast.success(translate($language, 'wd.enable_success'));
			await loadWebsite();
		} catch (err) { toast.error(err instanceof Error ? err.message : translate($language, 'wd.enable_failed')); }
	}

	async function retryWebsite() {
		if (!website) return;
		
		try {
			await api.post(`/api/v1/websites/${website.id}/retry`);
			toast.success(translate($language, 'wd.retry_success'));
			await loadWebsite();
		} catch (err) { toast.error(err instanceof Error ? err.message : translate($language, 'wd.retry_failed')); }
	}

	// Deployment
	async function checkDeployKey() {
		if (!website) return;
		deployKeyLoading = true;
		deployKeyError = '';
		try {
			const data = await api.get<{ public_key: string }>(`/api/v1/websites/${website.id}/deploy-key`);
			deployKey = data.public_key || '';
		} catch {
			deployKey = '';
		} finally {
			deployKeyLoading = false;
		}
	}

	async function generateDeployKey() {
		if (!website) return;
		deployKeyLoading = true;
		deployKeyError = '';
		try {
			const data = await api.post<{ public_key: string }>(`/api/v1/websites/${website.id}/deploy-key`);
			deployKey = data.public_key || '';
		} catch (err) {
			deployKeyError = err instanceof Error ? err.message : translate($language, 'wd.deploykey.generate_failed');
		} finally {
			deployKeyLoading = false;
		}
	}

	async function deleteDeployKey() {
		if (!website) return;
		deployKeyLoading = true;
		deployKeyError = '';
		try {
			await api.del(`/api/v1/websites/${website.id}/deploy-key`);
			deployKey = '';
		} catch (err) {
			deployKeyError = err instanceof Error ? err.message : translate($language, 'wd.deploykey.delete_failed');
		} finally {
			deployKeyLoading = false;
		}
	}

	async function copyDeployKey() {
		try {
			await navigator.clipboard.writeText(deployKey);
			deployKeyCopied = true;
			setTimeout(() => { deployKeyCopied = false; }, 2000);
		} catch { /* clipboard not available */ }
	}

	// Deploy confirmation: the modal lists what the deployment worker will
	// do for this site (see internal/deployment/service.go).
	let deployConfirmOpen = $state(false);
	interface DeployStep { key: string; params?: Record<string, string>; warn?: boolean }
	let deploySteps = $derived.by((): DeployStep[] => {
		if (!website) return [];
		const home = `/home/${website.web_user}`;
		const isLaravel = (website.framework || '').toLowerCase().includes('laravel');
		const inApp = isLaravel || website.app_type === 'go' || website.document_root === `${home}/app/public`;
		const dir = inApp ? `${home}/app` : website.document_root;
		const deployedBefore = deployments.some((d) => d.status === 'success');
		const steps: DeployStep[] = [];
		if (deployKey) steps.push({ key: 'wd.deploy.step.key' });
		if (isLaravel || !deployedBefore) {
			steps.push({ key: 'wd.deploy.step.wipe', params: { dir }, warn: true });
			steps.push({ key: 'wd.deploy.step.clone', params: { dir, branch: repoBranch || 'main' } });
			steps.push({ key: 'wd.deploy.step.restore' });
		} else {
			steps.push({ key: 'wd.deploy.step.pull', params: { dir, branch: repoBranch || 'main' } });
		}
		steps.push({ key: 'wd.deploy.step.perms' });
		if (website.app_type === 'go') {
			steps.push({ key: goAutoBuild === false ? 'wd.deploy.step.go_manual' : 'wd.deploy.step.go_build' });
		}
		return steps;
	});

	function stepText(step: DeployStep): string {
		let text = translate($language, step.key);
		for (const [k, v] of Object.entries(step.params ?? {})) text = text.replaceAll(`{${k}}`, v);
		return text;
	}

	async function deployNow() {
		if (!website || !repoUrl.trim()) return;
		deployConfirmOpen = false;
		deploying = true;
		
		try {
			// The API returns the created Deployment (202 Accepted), not a task.
			const d = await api.post<DeploymentEntry>(`/api/v1/websites/${website.id}/deploy`, {
				repo: repoUrl,
				branch: repoBranch
			});
			toast.success(d?.id ? translate($language, 'wd.deploy.started_id').replace('{id}', d.id.slice(-6).toLowerCase()) : translate($language, 'wd.deploy.started'));
			await loadDeployments();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.deploy.start_failed'));
		} finally {
			deploying = false;
		}
	}

	async function repairLayout() {
		if (!website) return;
		if (!confirm(translate($language, 'wd.deploy.repair_confirm'))) return;
		repairingLayout = true;

		try {
			const data = await api.post<{ output: string }>(`/api/v1/websites/${website.id}/repair-layout`, {});
			toast.success(data.output || translate($language, 'wd.deploy.repair_done'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.deploy.repair_failed'));
		} finally {
			repairingLayout = false;
		}
	}

	async function repairSSHAccess() {
		if (!website || repairingSSHAccess) return;
		repairingSSHAccess = true;

		try {
			await api.post(`/api/v1/websites/${website.id}/repair-ssh-access`, {});
			toast.success(translate($language, 'wd.ssh.repair_done'));
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.ssh.repair_failed'));
		} finally {
			repairingSSHAccess = false;
		}
	}

	async function uploadDeploy(event: Event) {
		if (!website) return;
		const input = event.target as HTMLInputElement;
		const file = input.files?.[0];
		if (!file) return;
		uploadingDeploy = true;
		
		try {
			const formData = new FormData();
			formData.append('file', file);
			const res = await fetch(`/api/v1/websites/${website.id}/upload-deploy`, {
				method: 'POST',
				headers: { 'X-CSRF-Token': getCSRFToken() },
				credentials: 'include',
				body: formData
			});
			if (!res.ok) throw new Error(translate($language, 'wd.deploy.upload_failed_status').replace('{status}', res.statusText));
			const json = await res.json();
			uploadDeployTaskId = json.data?.task_id || '';
			toast.success(translate($language, 'wd.deploy.upload_started'));
			input.value = '';
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.deploy.upload_failed'));
		} finally {
			uploadingDeploy = false;
		}
	}

	function hasActiveDeployments(deps: DeploymentEntry[]): boolean {
		return deps.some((d) => d.status === 'pending' || d.status === 'running');
	}

	function startDeploymentsPolling() {
		if (deploymentsPollTimer) return;
		deploymentsPollTimer = setInterval(() => {
			if (!website) {
				stopDeploymentsPolling();
				return;
			}
			void loadDeployments();
		}, 5000);
	}

	function stopDeploymentsPolling() {
		if (deploymentsPollTimer) {
			clearInterval(deploymentsPollTimer);
			deploymentsPollTimer = null;
		}
	}

	async function loadDeployments() {
		if (!website) return;
		deploymentsLoading = true;
		try {
			deployments = await api.get<DeploymentEntry[]>(`/api/v1/websites/${website.id}/deployments`) || [];
			deploymentsError = '';
			if (hasActiveDeployments(deployments)) {
				startDeploymentsPolling();
			} else {
				stopDeploymentsPolling();
			}
			// Surface the error log of the newest failed deployment automatically.
			const failed = deployments.find((d) => d.status === 'failed');
			if (failed && failed.id !== autoExpandedDeployment) {
				autoExpandedDeployment = failed.id;
				expandedDeploymentId = failed.id;
			}
		} catch (err) {
			deploymentsError = err instanceof Error ? err.message : translate($language, 'wd.deploy.load_failed');
		} finally {
			deploymentsLoading = false;
		}
	}

	async function cancelDeployment(dep: DeploymentEntry) {
		if (!confirm(translate($language, 'wd.deploy.cancel_confirm'))) return;
		try {
			await api.post(`/api/v1/deployments/${dep.id}/cancel`, {});
			toast.success(translate($language, 'wd.deploy.cancelled'));
			await loadDeployments();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.deploy.action_failed'));
		}
	}

	async function stopDeployment(dep: DeploymentEntry) {
		if (!confirm(translate($language, 'wd.deploy.stop_confirm'))) return;
		try {
			await api.post(`/api/v1/deployments/${dep.id}/cancel`, {});
			toast.success(translate($language, 'wd.deploy.stopped'));
			await loadDeployments();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.deploy.action_failed'));
		}
	}

	async function deleteDeployment(dep: DeploymentEntry) {
		if (!confirm(translate($language, 'wd.deploy.delete_confirm'))) return;
		try {
			await api.del(`/api/v1/deployments/${dep.id}`);
			toast.success(translate($language, 'wd.deploy.deleted'));
			await loadDeployments();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.deploy.action_failed'));
		}
	}

	// Commands
	async function loadCommandPresets() {
		if (!website) return;
		commandsLoading = true;
		commandsError = '';
		try {
			commandPresets = await api.get<CommandPreset[]>(`/api/v1/websites/${website.id}/command-presets`) || [];
		} catch (err) {
			commandsError = err instanceof Error ? err.message : translate($language, 'wd.cmd.load_failed');
		} finally {
			commandsLoading = false;
		}
	}

	async function runCommand(preset: CommandPreset) {
		if (!website) return;

		try {
			const data = await api.post<{ task_id: string }>(`/api/v1/websites/${website.id}/run-command`, {
				command: preset.label
			});
			commandTaskId = data.task_id || '';
			showCommandModal = true;
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.cmd.run_failed'));
		}
	}

	async function confirmRunCommand() {
		if (!pendingCommand || commandConfirmBusy) return;
		const preset = pendingCommand;
		commandConfirmBusy = true;
		await runCommand(preset);
		commandConfirmBusy = false;
		pendingCommand = null;
	}

	function groupedCommands(): Record<string, CommandPreset[]> {
		const groups: Record<string, CommandPreset[]> = {};
		for (const preset of commandPresets) {
			const cat = preset.category || 'other';
			if (!groups[cat]) groups[cat] = [];
			groups[cat].push(preset);
		}
		return groups;
	}

	// ─── Laravel .env ──────────────────────────────────────────────────

	async function loadEnv() {
		if (!website) return;
		envLoading = true;
		envError = '';
		try {
			const data = await api.get<{ exists: boolean; content: string }>(`/api/v1/websites/${website.id}/env`);
			envExists = data.exists;
			envRaw = data.content || '';
			if (envExists) syncEnvValues();
		} catch (err) {
			envError = err instanceof Error ? err.message : translate($language, 'wd.env.load_failed');
		} finally {
			envLoading = false;
		}
	}

	function syncEnvValues() {
		envValues = parseEnvFile(envRaw).map((entry) => ({ key: entry.key, value: entry.value }));
	}

	function switchEnvMode(mode: 'values' | 'raw') {
		if (mode === envMode) return;
		if (mode === 'raw') {
			// Fold edited values back into the raw content before switching.
			envRaw = applyEnvValues(envRaw, Object.fromEntries(envValues.map((row) => [row.key, row.value])));
		} else {
			syncEnvValues();
		}
		envMode = mode;
	}

	async function createEnvFile() {
		if (!website) return;
		envError = ''; envMsg = '';
		try {
			const data = await api.post<{ task_id: string }>(`/api/v1/websites/${website.id}/run-command`, {
				command: 'cp .env.example .env'
			});
			commandTaskId = data.task_id || '';
			showCommandModal = true;
			envMsg = translate($language, 'wd.env.copying');
			await pollEnvAfterCreate();
		} catch (err) {
			envError = err instanceof Error ? err.message : translate($language, 'wd.env.copy_failed');
		}
	}

	async function pollEnvAfterCreate() {
		// The copy runs in the background and is quick; poll until the file
		// appears so the editor can open right away.
		for (let i = 0; i < 15; i++) {
			await new Promise((resolve) => setTimeout(resolve, 1000));
			if (!website) return;
			try {
				const data = await api.get<{ exists: boolean; content: string }>(`/api/v1/websites/${website.id}/env`);
				if (data.exists) {
					envExists = true;
					envRaw = data.content || '';
					syncEnvValues();
					envMsg = translate($language, 'wd.env.created');
					return;
				}
			} catch {
				// Keep polling; the task may still be running.
			}
		}
		envError = translate($language, 'wd.env.not_created');
	}

	async function saveEnv() {
		if (!website) return;
		envSaving = true;
		envError = ''; envMsg = '';
		try {
			const content = envMode === 'values'
				? applyEnvValues(envRaw, Object.fromEntries(envValues.map((row) => [row.key, row.value])))
				: envRaw;
			await api.put(`/api/v1/websites/${website.id}/env`, { content });
			envRaw = content;
			syncEnvValues();
			envMsg = translate($language, 'wd.env.saved');
		} catch (err) {
			envError = err instanceof Error ? err.message : translate($language, 'wd.env.save_failed');
		} finally {
			envSaving = false;
		}
	}

	// Files: handled by WebsiteFilesSection.

	// Logs
	async function loadLogs(type: 'access' | 'error' | 'octane') {
		if (!website) return;
		logsLoading = true;
		logsError = '';
		try {
			const data = await api.get<{ content: string }>(`/api/v1/websites/${website.id}/logs/${type}?lines=100`);
			if (type === 'access') accessLogs = data.content || '';
			else if (type === 'octane') octaneLogs = data.content || '';
			else errorLogs = data.content || '';
		} catch (err) {
			logsError = err instanceof Error ? err.message : translate($language, 'wd.logs.load_failed');
		} finally {
			logsLoading = false;
		}
	}

	async function loadLogFiles() {
		if (!website) return;
		try {
			logFiles = await api.get<{ name: string; size: number }[]>(`/api/v1/websites/${website.id}/logs/files`);
		} catch {
			logFiles = [];
		}
	}

	async function clearLogs() {
		if (!website || !logClearTarget || logClearing) return;
		const target = logClearTarget;
		logClearing = true;
		try {
			const res = await api.post<{ bytes_freed: number }>(`/api/v1/websites/${website.id}/logs/clear`, { target });
			toast.success(translate($language, 'wd.logs.cleared').replace('{size}', formatBytes(res.bytes_freed || 0)));
			logClearTarget = '';
			if (target === 'all') {
				accessLogs = '';
				errorLogs = '';
			} else if (target === 'access') accessLogs = '';
			else errorLogs = '';
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.logs.clear_failed'));
		} finally {
			logClearing = false;
			void loadLogFiles();
		}
	}

	// Config

	async function saveProxyUpstream() {
		if (!website) return;
		proxySaving = true;
		proxyMsg = '';
		proxyError = '';
		try {
			website = await api.put<{ id: string }>(`/api/v1/websites/${website.id}/proxy`, {
				scheme: proxyScheme,
				host: proxyHost.trim(),
				port: Number(proxyPort)
			}) as never;
			proxyMsg = translate($language, 'wd.config.proxySaved');
		} catch (err) {
			proxyError = err instanceof Error ? err.message : translate($language, 'wd.config.proxyError');
		} finally {
			proxySaving = false;
		}
	}

	async function loadConfig() {
		if (!website) return;
		configLoading = true;
		configError = '';
		try {
			const query = configVariant === 'ssl' ? '?variant=ssl' : '';
			const data = await api.get<{ content: string; exists: boolean }>(`/api/v1/websites/${website.id}/config${query}`);
			configExists = data.exists !== false;
			configContent = configExists ? (data.content || '') : '';
		} catch (err) {
			configError = err instanceof Error ? err.message : translate($language, 'wd.config.load_failed');
		} finally {
			configLoading = false;
		}
	}

	async function saveConfig() {
		if (!website) return;
		configSaveMsg = ''; configError = '';
		try {
			await api.put(`/api/v1/websites/${website.id}/config`, { content: configContent, variant: configVariant });
			configSaveMsg = translate($language, 'wd.config.saved');
		} catch (err) {
			configError = err instanceof Error ? err.message : translate($language, 'wd.config.save_failed');
		}
	}

	async function switchConfigVariant(variant: 'http' | 'ssl') {
		if (configVariant === variant) return;
		configVariant = variant;
		configSaveMsg = '';
		await loadConfig();
	}

	// Domains
	async function addDomain() {
		if (!website || !addDomainName.trim()) return;
		addingDomain = true;
		
		try {
			await api.post(`/api/v1/websites/${website.id}/domains`, { name: addDomainName, type: addDomainType });
			toast.success(translate($language, 'wd.domains.added').replace('{name}', addDomainName));
			addDomainName = '';
			addDomainType = 'alias';
			await loadWebsite();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.domains.add_failed'));
		} finally {
			addingDomain = false;
		}
	}

	async function removeDomain(domainId: string) {
		if (!website) return;
		
		try {
			await api.del(`/api/v1/websites/${website.id}/domains/${domainId}`);
			toast.success(translate($language, 'wd.domains.removed'));
			await loadWebsite();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : translate($language, 'wd.domains.remove_failed'));
		}
	}

	// Copy utility
	let copiedField = $state('');
	async function copyText(text: string, field: string) {
		try {
			await navigator.clipboard.writeText(text);
			copiedField = field;
			setTimeout(() => { copiedField = ''; }, 2000);
		} catch { /* clipboard not available */ }
	}

	// ─── Tab change effects ───────────────────────────────────────────

	$effect(() => {
		if (activeTab === 'Deployment' && !deploymentTabInitialized && website) {
			deploymentTabInitialized = true;
			// Start from the repository/branch the site last deployed (and
			// the webhook deploys) instead of an empty form.
			if (!repoUrl.trim() && website.git_repo) repoUrl = website.git_repo;
			if (website.git_branch && (repoBranch === 'main' || !repoBranch.trim())) repoBranch = website.git_branch;
			void loadSSHPort();
			checkDeployKey();
			loadDeployments();
		}
	});

	$effect(() => {
		if (activeTab === 'Commands' && !commandsInitialized && website) {
			commandsInitialized = true;
			loadCommandPresets();
			if (website.framework === 'laravel' && !envInitialized) {
				envInitialized = true;
				loadEnv();
			}
		}
	});

	$effect(() => {
		if (activeTab === 'Overview' && website && !nodeRuntimeInitialized) {
			nodeRuntimeInitialized = true;
			loadNodeRuntime();
			loadHealth();
		}
	});

	$effect(() => {
		if (activeTab === 'Overview' && website && !octaneInitialized) {
			octaneInitialized = true;
			loadOctaneStatus();
		}
		if (activeTab === 'Overview' && website && !protectionLoaded) {
			protectionLoaded = true;
			void loadSiteProtection();
		}
	});

	$effect(() => {
		if (activeTab === 'Overview' && website) {
			loadPanelUsers();
		}
	});

	$effect(() => {
		if (activeTab === 'Overview' && website && canCloneSite) {
			if (!stagingDefaulted) {
				stagingDefaulted = true;
				const parts = website.domain.split('.');
				stagingDomain =
					parts.length >= 2 ? `staging.${parts.slice(0, -1).join('.')}` : `staging.${website.domain}`;
			}
			loadStagingClones();
		}
	});

	$effect(() => {
		if (activeTab === 'Logs' && !logsInitialized && website) {
			logsInitialized = true;
			loadLogs(logTab);
			void loadLogFiles();
		}
	});

	$effect(() => {
		if (activeTab === 'Config' && !configInitialized && website) {
			configInitialized = true;
			profileChoice = website.nginx_profile || '';
			proxyScheme = website.proxy_scheme || 'http';
			proxyHost = website.proxy_host || '';
			proxyPort = website.proxy_port ? String(website.proxy_port) : '';
			loadConfig();
		}
	});

	// ─── Lifecycle ────────────────────────────────────────────────────

	onMount(loadWebsite);

	onDestroy(() => {
		stopDeploymentsPolling();
	});
</script>

<svelte:window
	onkeydown={(e) => {
		if (e.key === 'Escape') {
			if (pendingCommand && !commandConfirmBusy) pendingCommand = null;
			if (showCommandModal) showCommandModal = false;
		}
	}}
/>

<div class="space-y-6">
	<!-- Back link -->
	<a href="/websites" class="inline-flex items-center gap-1 text-sm text-gray-400 hover:text-white transition-colors">
		<svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="2">
			<path stroke-linecap="round" stroke-linejoin="round" d="M15 19l-7-7 7-7" />
		</svg>
		{translate($language, 'wd.back')}
	</a>



	{#if loading}
		<div class="text-gray-400">{translate($language, 'wd.loading')}</div>
	{:else if error}
		<div class="p-4 bg-red-900/50 border border-red-700 rounded-lg text-red-300">{error}</div>
	{:else if website}
		<!-- Header -->
		<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
			<div class="flex flex-wrap items-center gap-3 mb-4">
				<h2 class="text-2xl font-bold text-white">{website.domain}</h2>
				<span class="inline-block px-2.5 py-0.5 rounded text-xs font-medium {statusBadgeClass(website.status)}">
					{website.status}
				</span>
			</div>
			<div class="flex flex-wrap gap-4 text-sm text-gray-400">
				<span>{translate($language, 'wd.app_type')} <span class="text-gray-200 capitalize">{website.app_type}</span></span>
				{#if appTypeUsesPHP(website.app_type)}
					<span>{translate($language, 'wd.php_version')} <span class="text-gray-200">{website.php_version}</span></span>
				{/if}
				<span>{translate($language, 'wd.ssl_label')} <span class={website.ssl_enabled ? 'text-green-400' : 'text-gray-300'}>{website.ssl_enabled ? translate($language, 'wd.enabled') : translate($language, 'wd.ssl_not_configured')}</span></span>
			</div>
		</div>

		<!-- Tab Navigation -->
		<div class="flex flex-wrap gap-1 border-b border-gray-700 pb-0">
			{#each tabs as tab}
				<button
					onclick={() => setActiveTab(tab)}
					class="px-4 py-2.5 text-sm font-medium rounded-t-lg transition-colors cursor-pointer
						{activeTab === tab
							? 'bg-gray-800 text-white border border-gray-700 border-b-gray-800 -mb-px'
							: 'text-gray-400 hover:text-gray-200 hover:bg-gray-800/50'}"
				>
					{translate($language, tabKeys[tab])}
				</button>
			{/each}
		</div>

		<!-- Tab Content -->
		<div class="mt-0">

			<!-- ============================================================ -->
			<!-- OVERVIEW TAB                                                  -->
			<!-- ============================================================ -->
			{#if activeTab === 'Overview'}
				<div class="space-y-4">
					{#if canManageUsers}
						<div class="p-4 bg-gray-800 border border-gray-700 rounded-lg">
							<div class="flex flex-wrap items-center justify-between gap-2">
								<h3 class="text-sm font-semibold text-white">{translate($language, 'wd.ownership.title')}</h3>
								<span class="text-xs text-gray-500">
									{translate($language, 'wd.ownership.owner')} <span class="text-gray-300">{website.owner_email || website.created_by || translate($language, 'wd.ownership.legacy')}</span>
								</span>
							</div>
							{#if website.created_by}
								<p class="mt-1 text-xs text-gray-500">
									{website.created_by === $authUser?.id ? translate($language, 'wd.ownership.yours') : translate($language, 'wd.ownership.other')}
								</p>
							{/if}
							<p class="mt-1 text-xs text-gray-500">{translate($language, 'wd.ownership.desc')}</p>
							{#if confirmTransfer && transferTarget}
								<div class="mt-3 rounded-lg border border-yellow-700 bg-yellow-950 p-3">
									<p class="text-sm font-medium text-yellow-300">
										{translate($language, 'wd.ownership.confirm').replace('{domain}', website.domain).replace('{email}', transferTargetEmail)}
									</p>
									<p class="mt-1 text-xs text-yellow-400">{translate($language, 'wd.ownership.confirm_desc')}</p>
									<div class="mt-3 flex gap-2">
										<button
											type="button"
											onclick={transferOwnership}
											disabled={transferring}
											class="rounded-lg bg-yellow-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-yellow-700 disabled:opacity-50"
										>
											{transferring ? translate($language, 'wd.ownership.transferring') : translate($language, 'wd.ownership.transfer')}
										</button>
										<button
											type="button"
											onclick={() => (confirmTransfer = false)}
											class="rounded-lg bg-gray-600 px-3 py-1.5 text-xs text-white transition hover:bg-gray-500"
										>
											{translate($language, 'wd.ownership.cancel')}
										</button>
									</div>
								</div>
							{:else}
								<div class="mt-3 flex flex-wrap items-center gap-2">
									<select
										bind:value={transferTarget}
										class="rounded-lg border border-gray-600 bg-gray-900 px-2.5 py-1.5 text-xs text-gray-200 focus:border-blue-500 focus:outline-none"
										aria-label={translate($language, 'wd.ownership.new_owner')}
									>
										<option value="">{translate($language, 'wd.ownership.transfer_to')}</option>
										{#each panelUsers.filter((u) => u.id !== website?.created_by) as u (u.id)}
											<option value={u.id}>{u.email}</option>
										{/each}
									</select>
									<button
										type="button"
										onclick={() => (confirmTransfer = true)}
										disabled={!transferTarget || transferring}
										class="rounded-lg bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-40"
									>
										{translate($language, 'wd.ownership.transfer')}
									</button>
								</div>
							{/if}
							{#if transferMsg}<p class="mt-2 text-xs text-green-400">{transferMsg}</p>{/if}
							{#if transferError}<p class="mt-2 text-xs text-red-400">{transferError}</p>{/if}
						</div>
					{/if}

					{#if canManageProtection}
						<WebsiteStackSection {website} onchanged={loadWebsite} />
					{/if}

					{#if canCloneSite && website.status === 'active'}
						<div class="p-4 bg-gray-800 border border-gray-700 rounded-lg">
							<h3 class="text-sm font-semibold text-white">{translate($language, 'wd.staging.title')}</h3>
							<p class="mt-1 text-xs text-gray-500">{translate($language, 'wd.staging.desc')}</p>
							<div class="mt-3 flex flex-wrap items-center gap-2">
								<input
									type="text"
									bind:value={stagingDomain}
									placeholder="staging.{website.domain}"
									aria-label={translate($language, 'wd.staging.domain_label')}
									class="flex-1 min-w-48 rounded-lg border border-gray-600 bg-gray-900 px-2.5 py-1.5 font-mono text-xs text-gray-200 focus:border-blue-500 focus:outline-none"
								/>
								<button
									type="button"
									onclick={startStagingClone}
									disabled={stagingCloning || !stagingDomain.trim()}
									class="rounded-lg bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-40"
								>
									{stagingCloning ? translate($language, 'wd.staging.cloning') : translate($language, 'wd.staging.clone')}
								</button>
							</div>
							{#if stagingClones.length > 0}
								<div class="mt-3 space-y-1.5">
									{#each stagingClones as clone (clone.id)}
										<div class="flex flex-wrap items-center gap-2 text-xs">
											<a href={`/websites/${clone.target_website_id}`} class="font-mono text-gray-300 hover:text-blue-400">{clone.target_domain}</a>
											<span
												class="rounded-full px-2 py-0.5 text-[11px] font-medium {clone.status === 'completed'
													? 'bg-green-900/50 text-green-400'
													: clone.status === 'failed'
														? 'bg-red-900/50 text-red-400'
														: 'bg-yellow-900/50 text-yellow-400'}"
											>
												{stagingStatusLabel(clone.status)}
											</span>
											<span class="text-gray-500">{formatDate(clone.created_at)}</span>
											{#if clone.error}
												<span class="text-red-400">{clone.error}</span>
											{/if}
										</div>
									{/each}
								</div>
							{/if}
						</div>
					{/if}

					{#if website.app_type !== 'static'}
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
							<div class="flex flex-wrap items-center justify-between gap-2">
								<h3 class="text-sm font-semibold text-white">{translate($language, 'wd.health.title')}</h3>
								{#if health && health.last_checked_at}
									<span class="text-xs {health.consecutive_failures > 0 ? 'text-red-400' : 'text-green-400'}">
										{health.last_status || '—'} · {health.last_latency_ms}ms · {translate($language, 'wd.health.checked').replace('{date}', formatDate(health.last_checked_at))}
										{#if health.consecutive_failures > 0}· {translate($language, 'wd.health.consecutive_failures').replace('{count}', String(health.consecutive_failures))}{/if}
									</span>
								{/if}
							</div>
							<div class="mt-3 flex flex-wrap items-center gap-2">
								<input
									type="text"
									bind:value={healthURL}
									placeholder={`http://${website.domain}`}
									aria-label={translate($language, 'wd.health.url_label')}
									class="flex-1 min-w-48 rounded-lg border border-gray-600 bg-gray-900 px-2.5 py-1.5 font-mono text-xs text-gray-200 focus:border-blue-500 focus:outline-none"
								/>
								<input
									type="number"
									bind:value={healthExpected}
									min="100"
									max="599"
									aria-label={translate($language, 'wd.health.expected_label')}
									class="w-20 rounded-lg border border-gray-600 bg-gray-900 px-2.5 py-1.5 font-mono text-xs text-gray-200 focus:border-blue-500 focus:outline-none"
								/>
								<button
									type="button"
									onclick={saveHealth}
									disabled={healthBusy}
									class="rounded-lg bg-blue-600 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-blue-700 disabled:opacity-50"
								>
									{translate($language, 'wd.save')}
								</button>
								<button
									type="button"
									onclick={checkHealthNow}
									disabled={healthBusy}
									class="rounded-lg border border-gray-600 bg-gray-700 px-3 py-1.5 text-xs font-semibold text-gray-200 transition hover:bg-gray-600 disabled:opacity-50"
								>
									{healthBusy ? translate($language, 'wd.health.checking') : translate($language, 'wd.health.check_now')}
								</button>
							</div>
							<p class="mt-2 text-[11px] text-gray-500">
								{translate($language, 'wd.health.hint')}
							</p>
						</div>
					{/if}

					{#if website.status === 'failed' && website.error_message}
						<div class="p-3 bg-red-900/50 border border-red-700 rounded-lg text-red-300 text-sm">
							{website.error_message}
						</div>
					{/if}

					<WebsiteDiagnosticsSection websiteId={website.id} canManage={canUpdateWebsite} appService={['go', 'node', 'python', 'deno', 'bun'].includes(website.app_type)} />

					{#if pendingStatuses.includes(website.status)}
						<div class="p-3 bg-yellow-900/30 border border-yellow-700 rounded-lg text-yellow-300 text-sm">
							{translate($language, 'wd.provisioning')} <span class="font-medium">{website.status}</span>
						</div>
					{/if}

					<!-- Info Cards -->
					<div class="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-4">
							<div class="text-xs text-gray-400 uppercase tracking-wider mb-1 flex items-center justify-between gap-2">
								{translate($language, 'wd.docroot')}
								{#if !docRootEditing}
									<button type="button" onclick={openDocRootEdit} class="cursor-pointer text-[10px] normal-case tracking-normal text-blue-400 hover:text-blue-300">{translate($language, 'wd.docroot_edit')}</button>
								{/if}
							</div>
							{#if docRootEditing}
								<input
									type="text"
									bind:value={docRootValue}
									class="w-full rounded border border-gray-600 bg-gray-900 px-2 py-1.5 font-mono text-xs text-gray-200 focus:border-blue-500 focus:outline-none"
								/>
								<p class="mt-1 text-[10px] text-gray-500">{translate($language, 'wd.docroot_hint')}</p>
								<div class="mt-2 flex gap-2">
									<button type="button" onclick={saveDocRoot} disabled={docRootBusy} class="cursor-pointer rounded bg-blue-600 px-2.5 py-1 text-xs font-medium text-white transition hover:bg-blue-700 disabled:opacity-50">{docRootBusy ? translate($language, 'dbm.saving') : translate($language, 'wd.docroot_save')}</button>
									<button type="button" onclick={() => (docRootEditing = false)} class="cursor-pointer rounded border border-gray-600 px-2.5 py-1 text-xs text-gray-300 transition hover:bg-gray-700">{translate($language, 'wd.cancel')}</button>
								</div>
							{:else}
								<div class="text-sm text-gray-200 font-mono break-all">{website.document_root}</div>
							{/if}
						</div>
						{#if appTypeUsesPHP(website.app_type)}
							<div class="bg-gray-800 rounded-lg border border-gray-700 p-4">
								<div class="text-xs text-gray-400 uppercase tracking-wider mb-1 flex items-center justify-between gap-2">
									{translate($language, 'wd.phpver_label')}
									{#if !phpEditing && canUpdateWebsite}
										<button type="button" onclick={openPhpEdit} class="cursor-pointer text-[10px] normal-case tracking-normal text-blue-400 hover:text-blue-300">{translate($language, 'wd.docroot_edit')}</button>
									{/if}
								</div>
								{#if phpEditing}
									<select bind:value={phpValue} class="w-full cursor-pointer rounded border border-gray-600 bg-gray-900 px-2 py-1.5 font-mono text-xs text-gray-200 focus:border-blue-500 focus:outline-none">
										{#each phpOptions as version (version)}
											<option value={version}>{version}</option>
										{/each}
									</select>
									<p class="mt-1 text-[10px] text-gray-500">{translate($language, 'wd.phpver_hint')}</p>
									<div class="mt-2 flex gap-2">
										<button type="button" onclick={savePhpVersion} disabled={phpBusy} class="cursor-pointer rounded bg-blue-600 px-2.5 py-1 text-xs font-medium text-white transition hover:bg-blue-700 disabled:opacity-50">{phpBusy ? translate($language, 'dbm.saving') : translate($language, 'wd.phpver_save')}</button>
										<button type="button" onclick={() => (phpEditing = false)} class="cursor-pointer rounded border border-gray-600 px-2.5 py-1 text-xs text-gray-300 transition hover:bg-gray-700">{translate($language, 'wd.cancel')}</button>
									</div>
								{:else}
									<div class="text-sm text-gray-200 font-mono">{website.php_version}</div>
								{/if}
							</div>
						{/if}
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-4">
							<div class="text-xs text-gray-400 uppercase tracking-wider mb-1">{translate($language, 'wd.web_user')}</div>
							<div class="text-sm text-gray-200 font-mono">{website.web_user}</div>
						</div>
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-4">
							<div class="text-xs text-gray-400 uppercase tracking-wider mb-1">{translate($language, 'wd.created')}</div>
							<div class="text-sm text-gray-200">{formatDate(website.created_at)}</div>
						</div>
					</div>

					<!-- Node.js Runtime (moved from the Node.js page) -->
					<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
						<h3 class="text-lg font-semibold text-white mb-3">{translate($language, 'wd.node.title')}</h3>
						{#if nodeRuntimeError}
							<div class="mb-3 p-3 bg-red-900/50 border border-red-700 rounded-lg text-red-300 text-sm">
								{nodeRuntimeError}
								<button onclick={() => (nodeRuntimeError = '')} class="ml-2 text-red-400 hover:text-red-200 cursor-pointer">{translate($language, 'wd.dismiss')}</button>
							</div>
						{/if}
						{#if nodeRuntimeLoading}
							<div class="text-gray-400 text-sm">{translate($language, 'wd.node.loading')}</div>
						{:else}
								<div class="flex flex-wrap items-center justify-between gap-4">
									<div>
										{#if nodeRuntime}
											<p class="text-sm text-gray-300">
												{nodeRuntime.installed ? translate($language, 'wd.node.installed').replace('{version}', nodeRuntime.installed_version).replace('{npm}', nodeRuntime.npm_version) : translate($language, 'wd.node.not_installed')}
												· NVM {nodeRuntime.nvm_version || nodeRuntime.nvm_state}
											</p>
											<p class="flex flex-wrap items-center gap-2 text-xs text-gray-400">
												{translate($language, 'wd.node.selected').replace('{version}', nodeRuntime.selected_version || translate($language, 'wd.none'))}
												{#if nodeState !== 'none'}
													<span class="rounded-full px-2 py-0.5 text-[10px] font-semibold {nodeState === 'ok' ? 'bg-green-900/50 text-green-300' : nodeState === 'vulnerable' ? 'bg-red-900/60 text-red-200' : nodeState === 'eol' ? 'bg-gray-700 text-gray-200' : 'bg-yellow-900/50 text-yellow-200'}">{translate($language, `nd.rt.state.${nodeState}`)}</span>
												{/if}
											</p>
											{#if nodeRuntime.error_message}<p class="text-sm text-red-400">{nodeRuntime.error_message}</p>{/if}
										{:else}
											<p class="text-sm text-gray-400">{translate($language, 'wd.node.none_configured')}</p>
										{/if}
									</div>
									{#if canUpdateWebsite}
										<div class="flex flex-wrap gap-2">
											<select
												bind:value={nodeRuntimeChoice}
												aria-label={translate($language, 'wd.node.version_label')}
												disabled={!!nodeRuntimeTaskId}
												class="rounded border border-gray-600 bg-gray-900 px-3 py-2 text-gray-200"
											>
												{#each nodeVersionOptions as version}<option value={version}>Node.js {version}{version === '20' ? ' (EOL)' : version === '24' ? ` (${translate($language, 'wd.node.recommended')})` : ''}</option>{/each}
											</select>
											<button
												onclick={requestNodeRuntime}
												disabled={!!nodeRuntimeTaskId}
												class="rounded px-4 py-2 text-white text-sm font-semibold disabled:opacity-50 {nodeAction === 'update' && nodeState === 'vulnerable' ? 'bg-red-600 hover:bg-red-700' : 'bg-blue-600 hover:bg-blue-700'}"
											>
												{nodeAction === 'update'
													? translate($language, 'wd.node.update_patch')
													: nodeAction === 'switch'
														? translate($language, 'wd.node.switch_to').replace('{version}', nodeRuntimeChoice)
														: translate($language, 'wd.node.install_version').replace('{version}', nodeRuntimeChoice)}
											</button>
											{#if canRemoveNode}
												<button
													onclick={() => (nodeRemoveConfirm = true)}
													disabled={!!nodeRuntimeTaskId}
													class="cursor-pointer rounded border border-gray-600 bg-gray-700 px-4 py-2 text-sm font-medium text-gray-200 transition hover:border-red-500 hover:text-red-400 disabled:opacity-50"
												>
													{translate($language, 'wd.node.remove')}
												</button>
											{/if}
										</div>
									{/if}
								</div>
								{#if nodeState === 'vulnerable'}
									<p class="mt-3 text-xs text-red-300">{translate($language, 'wd.node.vulnerable_hint').replace('{baseline}', nodeRuntime?.security_baseline ?? '')}</p>
								{:else if nodeState === 'eol'}
									<p class="mt-3 text-xs text-yellow-300">{translate($language, 'wd.node.eol_hint')}</p>
								{/if}
							<TaskProgress bind:taskId={nodeRuntimeTaskId} storageKey="nodejs-task-{website.id}" onComplete={() => { nodeRuntimeTaskId = ''; void loadNodeRuntime(); }} />
						{/if}
					</div>

					<!-- SSH Access -->
					<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
						<div class="flex flex-wrap items-center justify-between gap-3">
							<div class="min-w-0">
								<h3 class="text-lg font-semibold text-white mb-1">{translate($language, 'wd.ssh.title')}</h3>
								<p class="text-sm text-gray-400">{translate($language, 'wd.ssh.hint')}</p>
							</div>
							{#if canUpdateWebsite}
								<button
									onclick={repairSSHAccess}
									disabled={repairingSSHAccess}
									class="rounded bg-blue-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-blue-700 disabled:opacity-50"
								>
									{repairingSSHAccess ? translate($language, 'wd.ssh.repairing') : translate($language, 'wd.ssh.repair')}
								</button>
							{/if}
						</div>
					</div>

					<!-- Laravel Octane (FrankenPHP) -->
					{#if website.framework === 'laravel' || website.app_type === 'laravel'}
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
							<div class="flex flex-wrap items-center justify-between gap-2 mb-3">
								<h3 class="text-lg font-semibold text-white">Laravel Octane (FrankenPHP)</h3>
							{#if octane?.enabled}
								<span class="inline-block px-2.5 py-0.5 rounded text-xs font-medium {octane.running ? 'bg-green-900 text-green-300' : octane.state === 'failed' ? 'bg-red-900 text-red-300' : 'bg-gray-700 text-gray-400'}">
									{octane.running
										? translate($language, 'wd.running')
										: octane.state === 'failed'
											? translate($language, 'wd.octane.failed')
											: translate($language, 'wd.stopped')}{#if !octane.running && octane.state && octane.state !== 'inactive'} · {octane.state}/{octane.sub_state}{/if}
								</span>
							{:else}
								<span class="inline-block px-2.5 py-0.5 rounded text-xs font-medium bg-gray-700 text-gray-400">{translate($language, 'wd.disabled')}</span>
							{/if}
						</div>

						{#if octane?.enabled && !octane.running && (octane.state === 'failed' || !octane.state) && octane.recent_logs?.length}
							<div class="mb-4 rounded-lg border border-red-700/60 bg-red-950/40 p-3">
								<p class="mb-1 text-xs font-semibold uppercase tracking-wider text-red-300">{translate($language, 'wd.octane.unit_logs')}</p>
								<pre class="max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono text-xs text-red-200">{octane.recent_logs.join('\n')}</pre>
							</div>
						{/if}

							{#if octaneLoading}
								<div class="text-gray-400 text-sm">{translate($language, 'wd.octane.loading')}</div>
							{:else if octane?.enabled}
								<div class="flex flex-wrap gap-4 text-sm text-gray-400 mb-4">
									<span>{translate($language, 'wd.port')} <span class="text-gray-200 font-mono">127.0.0.1:{octane.port}</span></span>
									<span>{translate($language, 'wd.octane.unit')} <span class="text-gray-200 font-mono">{octane.unit}</span></span>
									{#if octane.running && octane.served_by}
										<span>{translate($language, 'wd.octane.served_by')} <span class="font-medium text-green-300">{octane.served_by} (FrankenPHP)</span> ✓</span>
									{/if}
									{#if octane.frankenphp_version}
										<span>FrankenPHP: <span class="text-gray-200">v{octane.frankenphp_version}</span></span>
									{/if}
								</div>
								<div class="flex flex-wrap items-center gap-2">
									<button
										onclick={startOctane}
										disabled={octaneBusy || octane.running || !!octaneTaskId}
										class="px-3 py-1.5 bg-green-600 hover:bg-green-700 disabled:opacity-50 text-white text-sm rounded transition-colors cursor-pointer"
									>{translate($language, 'wd.start')}</button>
									<button
										onclick={() => octaneAction('stop')}
										disabled={octaneBusy || !octane.running}
										class="px-3 py-1.5 bg-yellow-600 hover:bg-yellow-700 disabled:opacity-50 text-white text-sm rounded transition-colors cursor-pointer"
									>{translate($language, 'wd.stop')}</button>
									<button
										onclick={() => octaneAction('restart')}
										disabled={octaneBusy}
										class="px-3 py-1.5 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white text-sm rounded transition-colors cursor-pointer"
									>{translate($language, 'wd.restart')}</button>
									<button
										onclick={reloadOctane}
										disabled={octaneBusy || !octane.running}
										class="px-3 py-1.5 bg-gray-700 hover:bg-gray-600 disabled:opacity-50 text-gray-200 text-sm rounded transition-colors cursor-pointer"
										title={translate($language, 'wd.octane.reload_title')}
									>octane:reload</button>
									<button
										onclick={disableOctane}
										disabled={octaneBusy}
										class="px-3 py-1.5 bg-red-600 hover:bg-red-700 disabled:opacity-50 text-white text-sm rounded transition-colors cursor-pointer"
									>{translate($language, 'wd.octane.disable')}</button>
									<select
										bind:value={octaneWorkersChoice}
										aria-label={translate($language, 'wd.octane.workers_label')}
										class="rounded border border-gray-600 bg-gray-900 px-2 py-1.5 text-sm text-gray-200"
									>
										{#each [1, 2, 4, 6, 8, 12, 16] as count}<option value={String(count)}>{translate($language, 'wd.octane.workers_count').replace('{count}', String(count))}</option>{/each}
									</select>
									<button
										onclick={saveOctaneWorkers}
										disabled={octaneBusy || octaneWorkersChoice === String(octane.workers || 4)}
										class="px-3 py-1.5 bg-gray-700 hover:bg-gray-600 disabled:opacity-50 text-gray-200 text-sm rounded transition-colors cursor-pointer"
									>{translate($language, 'wd.octane.save_workers')}</button>
								</div>
								<p class="mt-2 text-xs text-gray-500">{translate($language, 'wd.octane.workers_hint')}</p>
							{:else}
								<p class="text-sm text-gray-400 mb-3">
									{translate($language, 'wd.octane.desc')}<code class="text-gray-300 font-mono">laravel/octane</code>{translate($language, 'wd.octane.desc_tail')}
								</p>
								{#if octane && !octane.frankenphp_version}
									<div class="mb-3 p-3 bg-yellow-900/30 border border-yellow-700 rounded-lg text-yellow-300 text-sm">
										{translate($language, 'wd.frankenphp.not_installed')}
										{#if canInstallFrankenphp}
											<button onclick={installFrankenphp} class="ml-2 underline cursor-pointer hover:text-yellow-200">{translate($language, 'wd.frankenphp.install')} {octane ? '' : ''}</button>
										{:else}
											{translate($language, 'wd.frankenphp.ask_admin')}
										{/if}
									</div>
								{/if}
								<button
									onclick={enableOctane}
									disabled={octaneBusy || website.status !== 'active' || (!!octane && !octane.frankenphp_version)}
									class="px-4 py-2 bg-green-600 hover:bg-green-700 disabled:opacity-50 text-white text-sm font-medium rounded transition-colors cursor-pointer"
								>
									{octaneBusy ? translate($language, 'wd.working') : translate($language, 'wd.octane.enable')}
								</button>
							{/if}
							<TaskProgress
								bind:taskId={octaneTaskId}
								storageKey="octane-task-{website.id}"
								onComplete={() => { octaneTaskId = ''; octaneBusy = false; void loadOctaneStatus(); void loadWebsite(); }}
							/>
						</div>
					{/if}

					<!-- Actions -->
					<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
							<div class="flex flex-wrap items-center justify-between gap-2 mb-3">
								<h3 class="text-lg font-semibold text-white">{translate($language, 'wd.prot.title')}</h3>
								{#if canManageProtection}
									<div class="flex flex-wrap gap-2">
										<button
											type="button"
											onclick={() => toggleSiteProtection('waf')}
											disabled={protectionBusy !== '' || !siteProtection}
											class="cursor-pointer rounded-md px-3 py-2 text-sm font-medium transition disabled:opacity-50 {siteProtection?.waf ? 'bg-green-600 text-white hover:bg-green-700' : 'border border-gray-600 bg-gray-700 text-gray-200 hover:bg-gray-600'}"
										>
											{translate($language, 'wd.prot.waf')}
										</button>
										<button
											type="button"
											onclick={() => toggleSiteProtection('dos')}
											disabled={protectionBusy !== '' || !siteProtection}
											class="cursor-pointer rounded-md px-3 py-2 text-sm font-medium transition disabled:opacity-50 {siteProtection?.dos ? 'bg-green-600 text-white hover:bg-green-700' : 'border border-gray-600 bg-gray-700 text-gray-200 hover:bg-gray-600'}"
										>
											{translate($language, 'wd.prot.dos')}
										</button>
									</div>
								{/if}
							</div>
						<div class="mt-3 grid gap-3 sm:grid-cols-2">
							<div class="rounded-lg border border-gray-700 bg-gray-900/40 p-3">
								<p class="text-xs font-semibold text-gray-200">{translate($language, 'wd.prot.waf')}</p>
								<p class="mt-1 text-xs leading-relaxed text-gray-400">{translate($language, 'wd.prot.waf_desc')}</p>
							</div>
							<div class="rounded-lg border border-gray-700 bg-gray-900/40 p-3">
								<p class="text-xs font-semibold text-gray-200">{translate($language, 'wd.prot.dos')}</p>
								<p class="mt-1 text-xs leading-relaxed text-gray-400">{translate($language, 'wd.prot.dos_desc')}</p>
							</div>
						</div>
						{#if siteProtection?.waf}
							<div class="mt-3 rounded-lg border border-gray-700 bg-gray-900/40 p-3">
								<p class="text-xs font-semibold text-gray-200">{translate($language, 'wd.prot.rules_title')}</p>
								<p class="mt-0.5 text-[11px] text-gray-500">{translate($language, 'wd.prot.rules_hint')}</p>
								<details class="mt-2 rounded-md border border-blue-500/20 bg-blue-500/5 px-3 py-2 text-xs text-gray-300">
									<summary class="cursor-pointer font-medium text-blue-300">{translate($language, 'wd.prot.oauth_title')}</summary>
									<p class="mt-2 text-gray-400">{translate($language, 'wd.prot.oauth_why')}</p>
									<ol class="mt-2 list-decimal space-y-1 pl-4 text-gray-400">
										<li>{translate($language, 'wd.prot.oauth_step1')}</li>
										<li>{translate($language, 'wd.prot.oauth_step2')}</li>
										<li>{translate($language, 'wd.prot.oauth_step3')}</li>
									</ol>
									<p class="mt-2 font-medium text-gray-300">{translate($language, 'wd.prot.oauth_common')}</p>
									<div class="mt-1 space-y-1.5">
										{#each [{ id: '930120', key: 'wd.prot.oauth_rule_930120' }, { id: '931130', key: 'wd.prot.oauth_rule_931130' }] as known (known.id)}
											<div class="flex flex-wrap items-center gap-2">
												<code class="rounded bg-gray-800 px-1.5 py-0.5 font-mono text-gray-200">{known.id}</code>
												<span class="min-w-0 flex-1 text-gray-400">{translate($language, known.key)}</span>
												{#if (siteProtection?.excluded_rules ?? []).includes(known.id)}
													<span class="text-[10px] text-green-400">{translate($language, 'wd.prot.rules_excluded')}</span>
												{:else}
													<button type="button" onclick={() => excludeRule(known.id)} disabled={rulesBusy} class="cursor-pointer rounded border border-gray-600 px-2 py-0.5 text-[11px] text-gray-200 hover:border-yellow-500 hover:text-yellow-300 disabled:opacity-50">{translate($language, 'wd.prot.rules_exclude')}</button>
												{/if}
											</div>
										{/each}
									</div>
									<p class="mt-2 text-gray-500">{translate($language, 'wd.prot.oauth_safety')}</p>
								</details>
								{#if (siteProtection.excluded_rules ?? []).length > 0}
									<div class="mt-2 flex flex-wrap gap-1.5">
										{#each siteProtection.excluded_rules ?? [] as rule (rule)}
											<span class="inline-flex items-center gap-1 rounded-full bg-gray-700 px-2.5 py-0.5 font-mono text-xs text-gray-200">
												{rule}
												<button type="button" onclick={() => includeRule(rule)} disabled={rulesBusy} aria-label={translate($language, 'wd.prot.rules_remove').replace('{id}', rule)} class="cursor-pointer text-gray-400 hover:text-red-400 disabled:opacity-50">✕</button>
											</span>
										{/each}
									</div>
								{/if}
								<form class="mt-2 flex gap-2" onsubmit={(e) => { e.preventDefault(); excludeRule(ruleToExclude); }}>
									<input bind:value={ruleToExclude} inputmode="numeric" maxlength={7} placeholder="930120" aria-label={translate($language, 'wd.prot.rules_input')} class="w-32 rounded-md border border-gray-600 bg-gray-900 px-2.5 py-1.5 font-mono text-xs text-gray-200 focus:border-blue-500 focus:outline-none" />
									<button type="submit" disabled={rulesBusy || !/^[0-9]{1,7}$/.test(ruleToExclude.trim())} class="cursor-pointer rounded-md border border-gray-600 bg-gray-700 px-3 py-1.5 text-xs font-medium text-gray-200 transition hover:bg-gray-600 disabled:opacity-50">{translate($language, 'wd.prot.rules_add')}</button>
								</form>
							</div>
						{/if}
						{#if siteProtection?.waf || siteProtection?.dos}
							<div class="mt-3 rounded-lg border border-gray-700 bg-gray-900/40 p-3">
								<div class="flex flex-wrap items-center justify-between gap-2">
									<p class="text-xs font-semibold text-gray-200">{translate($language, 'wd.prot.report_title')}</p>
									<div class="flex items-center gap-2">
										<button type="button" onclick={loadProtectionReport} disabled={protectionReportLoading} class="cursor-pointer rounded-md px-2 py-1 text-xs text-gray-400 transition hover:text-gray-200 disabled:opacity-50">
											{protectionReportLoading ? translate($language, 'wd.prot.report_loading') : translate($language, 'wd.prot.report_refresh')}
										</button>
										<button type="button" onclick={() => (protectionReportOpen = true)} disabled={!protectionReport} class="cursor-pointer rounded-md border border-gray-600 bg-gray-700 px-3 py-1.5 text-xs font-medium text-gray-200 transition hover:bg-gray-600 disabled:opacity-50">
											{translate($language, 'wd.prot.report_open')}
										</button>
									</div>
								</div>
								{#if protectionReport}
									<div class="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-3">
										{#if siteProtection?.waf}
											<div class="rounded-md bg-gray-800 px-3 py-2">
												<p class="text-lg font-semibold tabular-nums {protectionReport.waf_blocked > 0 ? 'text-red-400' : 'text-gray-100'}">{protectionReport.waf_blocked}</p>
												<p class="text-[11px] text-gray-400">{translate($language, 'wd.prot.report_waf_blocked')}</p>
											</div>
										{/if}
										{#if siteProtection?.dos}
											<div class="rounded-md bg-gray-800 px-3 py-2">
												<p class="text-lg font-semibold tabular-nums {protectionReport.dos_limited > 0 ? 'text-yellow-400' : 'text-gray-100'}">{protectionReport.dos_limited}</p>
												<p class="text-[11px] text-gray-400">{translate($language, 'wd.prot.report_dos_limited')}</p>
											</div>
										{/if}
										<div class="rounded-md bg-gray-800 px-3 py-2">
											<p class="truncate text-sm font-semibold font-mono text-gray-100" title={protectionReport.top_ips[0]?.key}>{protectionReport.top_ips[0]?.key ?? '—'}</p>
											<p class="text-[11px] text-gray-400">{translate($language, 'wd.prot.report_top_ip')}</p>
										</div>
									</div>
									{#if !protectionReport.log_available}
										<p class="mt-2 text-[11px] text-gray-500">{translate($language, 'wd.prot.report_no_log')}</p>
									{/if}
								{:else if !protectionReportLoading}
									<p class="mt-2 text-[11px] text-gray-500">{translate($language, 'wd.prot.report_failed')}</p>
								{/if}
							</div>
						{/if}
						<p class="mt-3 text-xs text-gray-500">{translate($language, 'wd.prot.desc')}</p>
					</div>

						<div class="flex flex-wrap gap-2">
							{#if website.status === 'suspended' || website.status === 'disabled'}
								<button
									onclick={enableWebsite}
									class="px-3 py-1.5 bg-green-600 hover:bg-green-700 text-white text-sm rounded transition-colors cursor-pointer"
								>
									{translate($language, 'wd.enable')}
								</button>
							{/if}
							{#if website.status === 'failed'}
								<button
									onclick={retryWebsite}
									class="px-3 py-1.5 bg-yellow-600 hover:bg-yellow-700 text-white text-sm rounded transition-colors cursor-pointer"
								>
									{translate($language, 'wd.retry')}
								</button>
							{/if}
						</div>
					</div>
				</div>

			<!-- ============================================================ -->
			<!-- DEPLOYMENT TAB                                                -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Deployment'}
				<div class="space-y-6">
					{#if website.app_type === 'go'}
						<WebsiteGoBuildSection websiteID={website.id} canUpdate={canUpdateWebsite} bind:autoBuild={goAutoBuild} />
					{/if}
					<div class="grid gap-6 lg:grid-cols-2 items-start">
					<!-- Git Repository -->
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
							<div class="mb-4 flex flex-wrap items-center gap-2">
								<h3 class="text-lg font-semibold text-white">{translate($language, 'wd.deploy.repo_title')}</h3>
								{#if website?.app_type === 'go' && goAutoBuild !== false}
									<span class="rounded-full bg-green-900/50 px-2.5 py-0.5 text-[11px] font-medium text-green-400">{translate($language, 'wd.deploy.autoBuild')}</span>
								{/if}
							</div>
						<div class="space-y-4">
							<!-- Provider -->
							<div>
								<label for="git-provider" class="block text-sm text-gray-400 mb-1">{translate($language, 'wd.deploy.provider')}</label>
								<select
									id="git-provider"
									bind:value={gitProvider}
									class="w-full max-w-xs px-3 py-2 bg-gray-900 border border-gray-600 rounded text-gray-200 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500"
								>
									<option value="github">GitHub</option>
									<option value="gitlab">GitLab</option>
									<option value="bitbucket">Bitbucket</option>
									<option value="custom">{translate($language, 'wd.custom')}</option>
								</select>
							</div>

							<!-- Repo URL -->
							<div>
								<label for="repo-url" class="block text-sm text-gray-400 mb-1">{translate($language, 'wd.deploy.repo_url')}</label>
								<input
									id="repo-url"
									type="text"
									bind:value={repoUrl}
									placeholder="git@github.com:user/repo.git"
									class="w-full px-3 py-2 bg-gray-900 border border-gray-600 rounded text-gray-200 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500"
								/>
							</div>

							<!-- Branch -->
							<div>
								<label for="repo-branch" class="block text-sm text-gray-400 mb-1">{translate($language, 'wd.branch')}</label>
								<input
									id="repo-branch"
									type="text"
									bind:value={repoBranch}
									placeholder="main"
									class="w-full max-w-xs px-3 py-2 bg-gray-900 border border-gray-600 rounded text-gray-200 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500"
								/>
							</div>

							<!-- Visibility -->
							<div>
								<span class="block text-sm text-gray-400 mb-2">{translate($language, 'wd.deploy.visibility')}</span>
								<div class="flex gap-4">
									<label class="flex items-center gap-2 cursor-pointer">
										<input type="radio" bind:group={repoVisibility} value="public" class="accent-blue-500" />
										<span class="text-sm text-gray-200">{translate($language, 'wd.public')}</span>
									</label>
									<label class="flex items-center gap-2 cursor-pointer">
										<input type="radio" bind:group={repoVisibility} value="private" class="accent-blue-500" />
										<span class="text-sm text-gray-200">{translate($language, 'wd.private')}</span>
									</label>
								</div>
							</div>

							<!-- Deploy Key (visible when private) -->
							{#if repoVisibility === 'private'}
								<div class="p-4 bg-gray-900 rounded-lg border border-gray-700 space-y-3">
									<h4 class="text-sm font-medium text-gray-300">{translate($language, 'wd.deploykey.title')}</h4>

									{#if deployKeyError}
										<div class="text-red-400 text-sm">{deployKeyError}</div>
									{/if}

									{#if deployKey}
										<div class="space-y-2">
											<textarea
												readonly
												value={deployKey}
												rows={4}
												class="w-full bg-gray-950 border border-gray-700 rounded p-3 text-gray-300 text-xs font-mono resize-none focus:outline-none"
											></textarea>
											<div class="flex items-center gap-2">
												<button
													onclick={copyDeployKey}
													class="px-3 py-1.5 bg-blue-600 hover:bg-blue-700 text-white text-xs rounded transition-colors cursor-pointer"
												>
													{deployKeyCopied ? translate($language, 'wd.copied') : translate($language, 'wd.copy')}
												</button>
												<button
													onclick={deleteDeployKey}
													disabled={deployKeyLoading}
													class="px-3 py-1.5 bg-red-600 hover:bg-red-700 disabled:opacity-50 text-white text-xs rounded transition-colors cursor-pointer"
												>
													{translate($language, 'wd.deploykey.delete')}
												</button>
											</div>
											<p class="text-xs text-gray-400 mt-2">
												{translate($language, providerInstructions[gitProvider])}
											</p>
										</div>
									{:else}
										<button
											onclick={generateDeployKey}
											disabled={deployKeyLoading}
											class="px-3 py-1.5 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white text-sm rounded transition-colors cursor-pointer"
										>
											{deployKeyLoading ? translate($language, 'wd.deploykey.generating') : translate($language, 'wd.deploykey.generate')}
										</button>
									{/if}
								</div>
							{/if}

							<!-- Deploy Now -->
							<div class="flex items-center gap-3 pt-2">
								<button
									onclick={() => (deployConfirmOpen = true)}
									disabled={deploying || !repoUrl.trim()}
									class="px-4 py-2 bg-green-600 hover:bg-green-700 disabled:opacity-50 text-white text-sm font-medium rounded transition-colors cursor-pointer"
								>
									{deploying ? translate($language, 'wd.deploy.deploying') : translate($language, 'wd.deploy.now')}
								</button>
								{#if deploying}
									<span class="text-sm text-gray-400">{translate($language, 'wd.deploy.queued')}</span>
								{/if}
							</div>
						</div>

						{#if website.framework === 'laravel'}
							<div class="pt-4 border-t border-gray-700">
								<button
									onclick={repairLayout}
									disabled={repairingLayout}
									class="px-4 py-2 bg-yellow-600 hover:bg-yellow-700 disabled:opacity-50 text-white text-sm font-medium rounded transition-colors cursor-pointer"
								>
									{repairingLayout ? translate($language, 'wd.deploy.fixing') : translate($language, 'wd.deploy.fix')}
								</button>
								<p class="text-xs text-gray-500 mt-2">{translate($language, 'wd.deploy.fix_hint')}</p>
							</div>
						{/if}

						<div class="pt-4">
							<WebsiteDeployWebhook
								websiteID={website.id}
								repo={repoUrl}
								branch={repoBranch}
								bind:storedRepo={website.git_repo}
								bind:storedBranch={website.git_branch}
								bind:enabled={website.deploy_webhook_enabled}
								provider={gitProvider}
								canUpdate={canUpdateWebsite}
							/>
						</div>
					</div>

					<!-- Deployment History -->
					<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
						<div class="flex items-center justify-between mb-4">
							<h3 class="text-lg font-semibold text-white">{translate($language, 'wd.deploy.history')}</h3>
							<button
								onclick={loadDeployments}
								disabled={deploymentsLoading}
								class="px-3 py-1.5 bg-gray-700 hover:bg-gray-600 disabled:opacity-50 text-gray-300 text-xs rounded transition-colors cursor-pointer"
							>
								{deploymentsLoading ? translate($language, 'wd.loading_generic') : translate($language, 'wd.refresh')}
							</button>
						</div>

						{#if deploymentsLoading && deployments.length === 0}
							<div class="text-gray-400 text-sm">{translate($language, 'wd.deploy.loading')}</div>
						{:else if deploymentsError}
							<div class="p-3 bg-red-900/50 border border-red-700 rounded-lg text-red-300 text-sm">{deploymentsError}</div>
						{:else if deployments.length === 0}
							<div class="text-gray-400 text-sm">{translate($language, 'wd.deploy.empty')}</div>
						{:else}
							<div class="max-h-[640px] divide-y divide-gray-700/70 overflow-y-auto">
								{#each deployments as dep (dep.id)}
									<div class="py-3 first:pt-0">
										<div class="flex flex-wrap items-start justify-between gap-2">
											<button
												type="button"
												onclick={() => { expandedDeploymentId = expandedDeploymentId === dep.id ? null : dep.id; }}
												aria-expanded={expandedDeploymentId === dep.id}
												class="min-w-0 flex-1 cursor-pointer text-left"
											>
												<div class="flex flex-wrap items-center gap-2">
													<span class="inline-block px-2 py-0.5 rounded text-xs font-medium {deployStatusBadgeClass(dep.status)}">{dep.status}</span>
													<span class="font-mono text-sm text-gray-200">{dep.commit_hash ? dep.commit_hash.slice(0, 8) : '—'}</span>
													<span class="text-xs text-gray-400">{dep.branch || '-'}</span>
													{#if dep.status === 'failed'}
														<span class="text-xs text-red-400">{translate($language, 'wd.deploy.view_error')}</span>
													{/if}
												</div>
												{#if dep.repo}
													<p class="mt-1 truncate font-mono text-xs text-gray-300" title={dep.repo}>{dep.repo}</p>
												{:else}
													<p class="mt-1 text-xs italic text-gray-500">{translate($language, 'wd.deploy.repo_unknown')}</p>
												{/if}
												<p class="mt-1 text-xs text-gray-500">
													{formatDate(dep.created_at)}{dep.duration_ms ? ` · ${formatDuration(dep.duration_ms)}` : ''}
												</p>
											</button>
											<div class="flex shrink-0 items-center gap-1">
												{#if dep.status === 'running'}
													<button
														onclick={() => stopDeployment(dep)}
														class="px-2.5 py-1 bg-red-600 hover:bg-red-700 text-white text-xs rounded transition-colors cursor-pointer"
													>
														{translate($language, 'wd.deploy.stop')}
													</button>
												{/if}
												{#if dep.status === 'pending'}
													<button
														onclick={() => cancelDeployment(dep)}
														class="px-2.5 py-1 bg-yellow-600 hover:bg-yellow-700 text-white text-xs rounded transition-colors cursor-pointer"
													>
														{translate($language, 'wd.deploy.cancel')}
													</button>
												{/if}
												{#if dep.status !== 'running'}
													<button
														onclick={() => deleteDeployment(dep)}
														class="px-2.5 py-1 text-red-400 hover:bg-red-500/10 text-xs rounded transition-colors cursor-pointer"
													>
														{translate($language, 'wd.deploy.delete')}
													</button>
												{/if}
											</div>
										</div>
										{#if expandedDeploymentId === dep.id}
											<pre class="mt-2 text-xs bg-gray-950 rounded p-3 max-h-96 overflow-y-auto whitespace-pre-wrap font-mono {dep.status === 'failed' ? 'text-red-400' : 'text-gray-400'}">{dep.log || (dep.status === 'failed' ? translate($language, 'wd.deploy.failed_no_output') : translate($language, 'wd.deploy.no_output'))}</pre>
										{/if}
									</div>
								{/each}
							</div>
						{/if}
					</div>
					</div>

					<!-- Upload Files -->
					<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
						<h3 class="text-lg font-semibold text-white mb-4">{translate($language, 'wd.upload_title')}</h3>
						<p class="text-sm text-gray-400 mb-3">{translate($language, 'wd.upload_hint')}</p>
						<div class="flex items-center gap-3">
							<input
								type="file"
								accept=".zip,.tar.gz,.tgz"
								bind:this={uploadDeployFile}
								onchange={uploadDeploy}
								class="hidden"
							/>
							<button
								onclick={() => uploadDeployFile?.click()}
								disabled={uploadingDeploy}
								class="px-4 py-2 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white text-sm font-medium rounded transition-colors cursor-pointer"
							>
								{uploadingDeploy ? translate($language, 'wd.uploading') : translate($language, 'wd.upload_extract')}
							</button>
						</div>
						<TaskProgress bind:taskId={uploadDeployTaskId} storageKey="upload-deploy-task-{website.id}" />
					</div>

					<!-- Manual (SSH) -->
					<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
						<h3 class="text-lg font-semibold text-white mb-4">{translate($language, 'wd.manual_ssh')}</h3>
						<div class="space-y-3">
							<!-- The site account (web_...) is a nologin service user for
							     PHP-FPM; people log in with the owner's panel SSH account,
							     which holds ACLs on the site home. -->
							{#if sshLoginCommand}
								<div class="flex flex-wrap items-center gap-2">
									<span class="text-sm text-gray-400">SSH:</span>
									<code class="text-sm text-gray-200 font-mono bg-gray-900 px-2 py-1 rounded">{sshLoginCommand}</code>
									<button
										onclick={() => copyText(sshLoginCommand, 'ssh')}
										class="px-2 py-1 bg-gray-700 hover:bg-gray-600 text-gray-300 text-xs rounded transition-colors cursor-pointer"
									>
										{copiedField === 'ssh' ? translate($language, 'wd.copied') : translate($language, 'wd.copy')}
									</button>
								</div>
								<p class="text-xs text-gray-400">{translate($language, 'wd.ssh.login_hint')}</p>
							{:else}
								<p class="text-sm text-gray-400">{translate($language, 'wd.ssh.owner_only')}</p>
							{/if}
							<p class="text-xs text-gray-500">{translate($language, 'wd.ssh.site_user_note').replace('{user}', website?.web_user ?? '')}</p>
							<div class="flex items-center gap-2">
								<span class="text-sm text-gray-400">{translate($language, 'wd.docroot_label')}</span>
								<code class="text-sm text-gray-200 font-mono bg-gray-900 px-2 py-1 rounded">{website.document_root}</code>
								<button
									onclick={() => copyText(website?.document_root ?? '', 'docroot')}
									class="px-2 py-1 bg-gray-700 hover:bg-gray-600 text-gray-300 text-xs rounded transition-colors cursor-pointer"
								>
									{copiedField === 'docroot' ? translate($language, 'wd.copied') : translate($language, 'wd.copy')}
								</button>
							</div>
							<button
								onclick={() => setActiveTab('Terminal')}
								class="px-4 py-2 bg-gray-700 hover:bg-gray-600 text-white text-sm rounded transition-colors cursor-pointer"
							>
								{translate($language, 'wd.open_terminal')}
							</button>
						</div>
					</div>
				</div>

			<!-- ============================================================ -->
			<!-- SSL TAB                                                        -->
			<!-- ============================================================ -->
			{:else if activeTab === 'SSL'}
				<WebsiteSslSection {website} />

			<!-- ============================================================ -->
			<!-- COMMANDS TAB                                                   -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Commands'}
				<div class="space-y-6">
					{#if commandsLoading}
						<div class="text-gray-400 text-sm">{translate($language, 'wd.cmd.loading')}</div>
					{:else if commandsError}
						<div class="p-3 bg-red-900/50 border border-red-700 rounded-lg text-red-300 text-sm">{commandsError}</div>
					{:else if commandPresets.length === 0}
						<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
							<p class="text-gray-400 text-sm">{translate($language, 'wd.cmd.empty')}</p>
						</div>
					{:else}
						<div class="grid grid-cols-1 md:grid-cols-2 gap-6 items-start">
							{#each Object.entries(groupedCommands()) as [category, presets]}
								<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
									<h3 class="text-lg font-semibold text-white mb-3 capitalize">{category}</h3>
									<div class="flex flex-wrap gap-2">
										{#each presets as preset}
											<button
												type="button"
												onclick={() => (pendingCommand = preset)}
												class="px-3 py-2 text-sm rounded transition-colors cursor-pointer
													{preset.danger
														? 'bg-red-600 hover:bg-red-700 text-white'
														: 'bg-gray-700 hover:bg-gray-600 text-gray-200'}"
											>
												{preset.label}
											</button>
										{/each}
									</div>
								</div>
							{/each}

							{#if website.framework === 'laravel'}
								<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
									<div class="flex items-center justify-between mb-4">
										<h3 class="text-lg font-semibold text-white">Laravel .env</h3>
										{#if envExists}
											<div class="inline-flex rounded-lg border border-gray-600 p-1 bg-gray-900" role="group" aria-label={translate($language, 'wd.env.mode_label')}>
												<button
													type="button"
													onclick={() => switchEnvMode('values')}
													aria-pressed={envMode === 'values'}
													class="px-3 py-1.5 rounded text-sm transition-colors cursor-pointer {envMode === 'values' ? 'bg-blue-600 text-white' : 'text-gray-300 hover:bg-gray-700'}"
												>{translate($language, 'wd.env.edit_values')}</button>
												<button
													type="button"
													onclick={() => switchEnvMode('raw')}
													aria-pressed={envMode === 'raw'}
													class="px-3 py-1.5 rounded text-sm transition-colors cursor-pointer {envMode === 'raw' ? 'bg-blue-600 text-white' : 'text-gray-300 hover:bg-gray-700'}"
												>{translate($language, 'wd.env.manual')}</button>
											</div>
										{/if}
									</div>

									{#if envError}
										<div class="mb-3 p-3 bg-red-900/50 border border-red-700 rounded-lg text-red-300 text-sm">
											{envError}
											<button onclick={() => (envError = '')} class="ml-2 text-red-400 hover:text-red-200 cursor-pointer">{translate($language, 'wd.dismiss')}</button>
										</div>
									{/if}

									{#if envMsg}
										<div class="mb-3 p-3 bg-green-900/50 border border-green-700 rounded-lg text-green-300 text-sm">
											{envMsg}
											<button onclick={() => (envMsg = '')} class="ml-2 text-green-400 hover:text-green-200 cursor-pointer">{translate($language, 'wd.dismiss')}</button>
										</div>
									{/if}

									{#if envLoading}
										<div class="text-gray-400 text-sm">{translate($language, 'wd.env.loading')}</div>
									{:else if !envExists}
										<p class="text-sm text-gray-400 mb-3">{translate($language, 'wd.env.not_found_a')} <code class="text-gray-300 font-mono">.env</code>{translate($language, 'wd.env.not_found_b')}<code class="text-gray-300 font-mono">.env.example</code>{translate($language, 'wd.env.not_found_c')}</p>
										<button
											type="button"
											onclick={createEnvFile}
											class="px-4 py-2 bg-green-600 hover:bg-green-700 text-white text-sm font-medium rounded transition-colors cursor-pointer"
										>cp .env.example .env</button>
									{:else if envMode === 'values'}
										<div class="max-h-96 overflow-y-auto border border-gray-700 rounded">
											<table class="w-full">
												<thead>
												<tr class="border-b border-gray-700">
													<th class="text-left px-3 py-2 text-xs text-gray-400 uppercase tracking-wider font-medium">{translate($language, 'wd.env.key')}</th>
													<th class="text-left px-3 py-2 text-xs text-gray-400 uppercase tracking-wider font-medium">{translate($language, 'wd.env.value')}</th>
												</tr>
												</thead>
												<tbody class="divide-y divide-gray-700">
													{#each envValues as row}
														<tr>
															<td class="px-3 py-1.5 text-xs text-gray-300 font-mono align-middle">{row.key}</td>
															<td class="px-3 py-1.5">
																<input
																	bind:value={row.value}
																	aria-label={row.key}
																	class="w-full px-2 py-1 bg-gray-950 border border-gray-700 rounded text-xs font-mono text-gray-200 focus:outline-none focus:ring-2 focus:ring-blue-500"
																/>
															</td>
														</tr>
													{/each}
												</tbody>
											</table>
										</div>
										<button
											onclick={saveEnv}
											disabled={envSaving}
											class="mt-3 px-4 py-2 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white text-sm font-medium rounded transition-colors cursor-pointer"
										>
											{envSaving ? translate($language, 'wd.saving') : translate($language, 'wd.env.save')}
										</button>
									{:else}
										<textarea
											bind:value={envRaw}
											rows={16}
											spellcheck="false"
											aria-label={translate($language, 'wd.env.contents_label')}
											class="w-full bg-gray-950 border border-gray-700 rounded p-3 text-xs font-mono text-gray-200 resize-y focus:outline-none focus:ring-2 focus:ring-blue-500"
										></textarea>
										<button
											onclick={saveEnv}
											disabled={envSaving}
											class="mt-3 px-4 py-2 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white text-sm font-medium rounded transition-colors cursor-pointer"
										>
										{envSaving ? translate($language, 'wd.saving') : translate($language, 'wd.env.save')}
									</button>
										{/if}
							</div>
						{/if}
						</div>
					{/if}
				</div>

			<!-- ============================================================ -->
			<!-- BENCHMARK TAB                                                 -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Benchmark'}
				<div class="space-y-6">
					<section class="rounded-xl border border-gray-700 bg-gray-800 p-5 space-y-4">
						<div class="flex flex-wrap items-start justify-between gap-2">
							<div>
								<h3 class="text-lg font-semibold text-white">{translate($language, 'wd.bm.title')}</h3>
								<p class="mt-1 text-sm text-gray-400">{translate($language, 'wd.bm.subtitle')}</p>
							</div>
							<button
								onclick={() => (showBenchmarkHelp = true)}
								class="flex shrink-0 cursor-pointer items-center gap-1.5 rounded-lg border border-gray-600 bg-gray-700/50 px-3 py-1.5 text-xs font-medium text-gray-300 transition hover:border-blue-400/30 hover:text-white"
							>
								<svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5" aria-hidden="true">
									<path stroke-linecap="round" stroke-linejoin="round" d="M11.25 11.25l.041-.02a.75.75 0 011.063.852l-.708 2.836a.75.75 0 001.063.853l.041-.021M21 12a9 9 0 11-18 0 9 9 0 0118 0zm-9-3.75h.008v.008H12V8.25z" />
								</svg>
								{translate($language, 'wd.bm.help.open')}
							</button>
						</div>
						<div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
							<div>
								<label for="bm-duration" class="mb-1 block text-xs uppercase tracking-wider text-gray-400">{translate($language, 'wd.bm.duration')}</label>
								<select id="bm-duration" bind:value={benchmarkDuration} class="w-full rounded border border-gray-600 bg-gray-700 px-3 py-2 text-sm text-white">
									<option value={5}>5</option>
									<option value={10}>10</option>
									<option value={30}>30</option>
									<option value={60}>60</option>
								</select>
							</div>
							<div>
								<label for="bm-concurrency" class="mb-1 block text-xs uppercase tracking-wider text-gray-400">{translate($language, 'wd.bm.concurrency')}</label>
								<select id="bm-concurrency" bind:value={benchmarkConcurrency} class="w-full rounded border border-gray-600 bg-gray-700 px-3 py-2 text-sm text-white">
									<option value={5}>5</option>
									<option value={10}>10</option>
									<option value={25}>25</option>
									<option value={50}>50</option>
								</select>
							</div>
							<div>
								<label for="bm-path" class="mb-1 block text-xs uppercase tracking-wider text-gray-400">{translate($language, 'wd.bm.path')}</label>
								<input
									id="bm-path"
									type="text"
									bind:value={benchmarkPath}
									placeholder={translate($language, 'wd.bm.path_example')}
									class="w-full rounded border border-gray-600 bg-gray-700 px-3 py-2 font-mono text-sm text-white placeholder:text-gray-500"
								/>
							</div>
							<div class="flex items-end">
								<button
									onclick={startBenchmark}
									disabled={benchmarkStarting || !!benchmarkTaskId}
									class="w-full cursor-pointer rounded bg-blue-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-blue-700 disabled:opacity-50"
								>
									{benchmarkStarting ? translate($language, 'wd.bm.starting') : translate($language, 'wd.bm.run')}
								</button>
							</div>
						</div>
						<p class="text-xs text-gray-500">{translate($language, 'wd.bm.note')}</p>
					</section>

					{#if benchmarkTaskId}
						<section class="rounded-xl border border-gray-700 bg-gray-800 p-5">
							<h3 class="mb-3 text-lg font-semibold text-white">{translate($language, 'wd.bm.progress')}</h3>
							<TaskProgress bind:taskId={benchmarkTaskId} onComplete={() => { void loadBenchmarkResult(); }} />
						</section>
					{/if}

					{#if benchmarkResult}
						<section class="space-y-4">
							<div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
								<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
									<p class="text-[10px] font-semibold uppercase tracking-[0.16em] text-gray-500">{translate($language, 'wd.bm.rps')}</p>
									<p class="mt-1 text-xl font-bold text-white">{benchmarkResult.requests_per_second.toFixed(0)}</p>
								</div>
								<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
									<p class="text-[10px] font-semibold uppercase tracking-[0.16em] text-gray-500">{translate($language, 'wd.bm.total')}</p>
									<p class="mt-1 text-xl font-bold text-white">{benchmarkResult.total_requests}</p>
								</div>
								<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
									<p class="text-[10px] font-semibold uppercase tracking-[0.16em] text-gray-500">{translate($language, 'wd.bm.ok')}</p>
									<p class="mt-1 text-xl font-bold text-green-400">{benchmarkResult.ok_requests}</p>
								</div>
								<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
									<p class="text-[10px] font-semibold uppercase tracking-[0.16em] text-gray-500">{translate($language, 'wd.bm.failed')}</p>
									<p class="mt-1 text-xl font-bold {benchmarkResult.failed_requests > 0 ? 'text-red-400' : 'text-white'}">{benchmarkResult.failed_requests}</p>
								</div>
							</div>

							<div class="overflow-x-auto rounded-xl border border-gray-700">
								<table class="w-full text-left text-sm">
									<thead class="bg-gray-700/40 text-xs uppercase tracking-wider text-gray-400">
										<tr>
											<th class="px-4 py-2.5">{translate($language, 'wd.bm.avg')}</th>
											<th class="px-4 py-2.5">{translate($language, 'wd.bm.min')}</th>
											<th class="px-4 py-2.5">p50</th>
											<th class="px-4 py-2.5">p90</th>
											<th class="px-4 py-2.5">p95</th>
											<th class="px-4 py-2.5">p99</th>
											<th class="px-4 py-2.5">{translate($language, 'wd.bm.max')}</th>
										</tr>
									</thead>
									<tbody>
										<tr>
											<td class="px-4 py-2.5 text-white">{benchmarkResult.latency_ms.avg.toFixed(1)}</td>
											<td class="px-4 py-2.5 text-gray-300">{benchmarkResult.latency_ms.min.toFixed(1)}</td>
											<td class="px-4 py-2.5 text-gray-300">{benchmarkResult.latency_ms.p50.toFixed(1)}</td>
											<td class="px-4 py-2.5 text-gray-300">{benchmarkResult.latency_ms.p90.toFixed(1)}</td>
											<td class="px-4 py-2.5 text-gray-300">{benchmarkResult.latency_ms.p95.toFixed(1)}</td>
											<td class="px-4 py-2.5 text-gray-300">{benchmarkResult.latency_ms.p99.toFixed(1)}</td>
											<td class="px-4 py-2.5 text-gray-300">{benchmarkResult.latency_ms.max.toFixed(1)}</td>
										</tr>
									</tbody>
								</table>
							</div>

							<div class="rounded-xl border border-gray-700 bg-gray-800 p-4">
								<p class="text-[10px] font-semibold uppercase tracking-[0.16em] text-gray-500">{translate($language, 'wd.bm.statuses')}</p>
								<div class="mt-2 flex flex-wrap gap-2">
									{#each Object.entries(benchmarkResult.status_counts) as [status, count]}
										<span class="rounded-full bg-gray-700/60 px-2.5 py-0.5 text-xs text-gray-200">{status}: {count}</span>
									{/each}
								</div>
							</div>
						</section>
					{/if}

					{#if showBenchmarkHelp}
						<div
							class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
							role="dialog"
							aria-modal="true"
							tabindex="-1"
							onclick={(e) => { if (e.target === e.currentTarget) showBenchmarkHelp = false; }}
							onkeydown={(e) => { if (e.key === 'Escape' || e.key === 'Esc') { showBenchmarkHelp = false; } }}
						>
							<div class="max-h-[85vh] w-full max-w-2xl space-y-4 overflow-y-auto rounded-xl border border-gray-700 bg-gray-800 p-6">
								<div class="flex items-start justify-between gap-3">
									<h3 class="text-lg font-semibold text-white">{translate($language, 'wd.bm.help.title')}</h3>
									<button
										onclick={() => (showBenchmarkHelp = false)}
										class="cursor-pointer rounded-lg p-1.5 text-gray-400 transition hover:bg-white/5 hover:text-white"
										aria-label={translate($language, 'wd.bm.help.close')}
									>
										<svg class="h-5 w-5" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
											<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12" />
										</svg>
									</button>
								</div>

								<div>
									<h4 class="text-sm font-semibold text-blue-300">{translate($language, 'wd.bm.help.what')}</h4>
									<p class="mt-1 text-sm leading-relaxed text-gray-300">{translate($language, 'wd.bm.help.what_text')}</p>
								</div>

								<div>
									<h4 class="text-sm font-semibold text-blue-300">{translate($language, 'wd.bm.help.workflow')}</h4>
									<ol class="mt-1 list-decimal space-y-1 pl-5 text-sm leading-relaxed text-gray-300">
										<li>{translate($language, 'wd.bm.help.wf1')}</li>
										<li>{translate($language, 'wd.bm.help.wf2')}</li>
										<li>{translate($language, 'wd.bm.help.wf3')}</li>
										<li>{translate($language, 'wd.bm.help.wf4')}</li>
									</ol>
								</div>

								<div>
									<h4 class="text-sm font-semibold text-blue-300">{translate($language, 'wd.bm.help.reading')}</h4>
									<p class="mt-1 text-sm leading-relaxed text-gray-300">{translate($language, 'wd.bm.help.reading_text')}</p>
								</div>

								<div>
									<h4 class="text-sm font-semibold text-blue-300">{translate($language, 'wd.bm.help.caveat')}</h4>
									<p class="mt-1 text-sm leading-relaxed text-gray-300">{translate($language, 'wd.bm.help.caveat_text')}</p>
								</div>

								<div>
									<h4 class="text-sm font-semibold text-blue-300">{translate($language, 'wd.bm.help.tools')}</h4>
									<p class="mt-1 text-sm leading-relaxed text-gray-300">{translate($language, 'wd.bm.help.tools_text')}</p>
									<pre class="mt-2 overflow-x-auto rounded-lg bg-gray-900/70 p-3 font-mono text-xs text-gray-300">wrk -t2 -c50 -d15s --latency https://{website?.domain ?? 'domain-anda.com'}/
wrk -t2 -c50 -d15s http://127.0.0.1:{octane?.port ?? 8100}/   <span class="text-gray-500"># {translate($language, 'wd.bm.help.app_only')}</span>
ab -n 2000 -c 50 https://{website?.domain ?? 'domain-anda.com'}/</pre>
								</div>
							</div>
						</div>
					{/if}
				</div>

			<!-- ============================================================ -->
			<!-- FILES TAB                                                     -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Bandwidth'}
				<WebsiteBandwidthSection websiteId={website.id} />

			{:else if activeTab === 'Files'}
				<WebsiteFilesSection {website} />

			<!-- ============================================================ -->
			<!-- TERMINAL TAB                                                  -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Queue'}
				<WebsiteQueueSection websiteID={website.id} domain={website.domain} />

			{:else if activeTab === 'Cron Jobs'}
				<WebsiteCronSection websiteID={website.id} domain={website.domain} />

			{:else if activeTab === 'Dependencies'}
				<DependencyAuditPanel websiteID={website.id} />

			{:else if activeTab === 'PHP Settings'}
				<div class="space-y-6">
					<WebsitePhpSettingsSection websiteID={website.id} appType={website.app_type} />
					{#if website.app_type !== 'static' && website.php_version}
						<WebsiteFpmPoolSection websiteID={website.id} />
					{/if}
				</div>

			{:else if activeTab === 'App'}
				<WebsiteAppSection websiteID={website.id} domain={website.domain} nodeVersion={website.node_version} runtime={website.app_type} />
				<WebsiteAppRestartAccess websiteID={website.id} canUpdate={canUpdateWebsite} />

			{:else if activeTab === 'WP Toolkit'}
				<WebsiteWpToolkitSection websiteID={website.id} domain={website.domain} />

			{:else if activeTab === 'Terminal'}
				<TerminalConsole
					endpoint={terminalEndpoint}
					active={activeTab === 'Terminal'}
					title={website.web_user}
					heightClass="h-[26rem]"
				/>

			<!-- ============================================================ -->
			<!-- LOGS TAB                                                      -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Logs'}
				<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
					<h3 class="text-lg font-semibold text-white mb-3">{translate($language, 'wd.logs.title')}</h3>

					<div class="flex gap-2 mb-4">
						<button
							onclick={() => { logTab = 'access'; loadLogs('access'); }}
							class="px-3 py-1.5 text-sm rounded transition-colors cursor-pointer {logTab === 'access'
								? 'bg-blue-600 text-white'
								: 'bg-gray-700 text-gray-300 hover:bg-gray-600'}"
						>
							{translate($language, 'wd.logs.access')}
						</button>
						<button
							onclick={() => { logTab = 'error'; loadLogs('error'); }}
							class="px-3 py-1.5 text-sm rounded transition-colors cursor-pointer {logTab === 'error'
								? 'bg-blue-600 text-white'
								: 'bg-gray-700 text-gray-300 hover:bg-gray-600'}"
						>
							{translate($language, 'wd.logs.error')}
						</button>
						{#if website.octane_enabled}
							<button
								onclick={() => { logTab = 'octane'; loadLogs('octane'); }}
								class="px-3 py-1.5 text-sm rounded transition-colors cursor-pointer {logTab === 'octane'
									? 'bg-blue-600 text-white'
									: 'bg-gray-700 text-gray-300 hover:bg-gray-600'}"
							>
								Octane
							</button>
						{/if}
					</div>

					{#if logsError}
						<div class="mb-2 text-red-400 text-sm">{logsError}</div>
					{/if}

					<div class="mb-2 flex flex-wrap items-center justify-between gap-2">
						<p class="text-xs text-gray-400">
							{#if logTab !== 'octane'}
								{translate($language, 'wd.logs.size')}: <span class="font-mono text-gray-200">{formatBytes(logSize(logTab))}</span>
								<span class="mx-1 text-gray-600">·</span>
							{/if}
							{translate($language, 'wd.logs.total_size')}: <span class="font-mono text-gray-200">{formatBytes(logsTotalSize)}</span>
						</p>
						<div class="flex flex-wrap items-center gap-2">
							<button
								onclick={() => { loadLogs(logTab); void loadLogFiles(); }}
								disabled={logsLoading}
								class="px-2.5 py-1 bg-gray-700 hover:bg-gray-600 disabled:opacity-50 text-gray-300 text-xs rounded transition-colors cursor-pointer"
							>
								{logsLoading ? translate($language, 'wd.loading_generic') : translate($language, 'wd.refresh')}
							</button>
							{#if canUpdateWebsite}
								{#if logTab !== 'octane'}
									<button
										onclick={() => (logClearTarget = logTab === 'access' ? 'access' : 'error')}
										disabled={logClearing}
										class="px-2.5 py-1 rounded border border-red-700 bg-red-900/30 text-red-300 hover:bg-red-900/50 disabled:opacity-50 text-xs transition-colors cursor-pointer"
									>
										{translate($language, logTab === 'access' ? 'wd.logs.clear_access' : 'wd.logs.clear_error')}
									</button>
								{/if}
								<button
									onclick={() => (logClearTarget = 'all')}
									disabled={logClearing}
									class="px-2.5 py-1 rounded bg-red-600 text-white hover:bg-red-700 disabled:opacity-50 text-xs font-semibold transition-colors cursor-pointer"
								>
									{translate($language, 'wd.logs.clear_all')}
								</button>
							{/if}
						</div>
					</div>

					<textarea
						readonly
						value={logTab === 'access' ? accessLogs : logTab === 'octane' ? octaneLogs : errorLogs}
						class="w-full h-64 bg-gray-950 border border-gray-700 rounded p-3 text-gray-300 text-xs font-mono resize-y focus:outline-none"
					></textarea>

					{#if logFiles.length > 0}
						<div class="mt-4">
							<p class="mb-1.5 text-xs font-semibold uppercase tracking-wider text-gray-400">{translate($language, 'wd.logs.files')}</p>
							<div class="divide-y divide-gray-700/60 rounded-lg border border-gray-700">
								{#each logFiles as file (file.name)}
									<div class="flex items-center justify-between gap-3 px-3 py-1.5 text-xs">
										<span class="truncate font-mono text-gray-300">{file.name}</span>
										<span class="shrink-0 font-mono tabular-nums text-gray-400">{formatBytes(file.size)}</span>
									</div>
								{/each}
							</div>
						</div>
					{/if}
				</div>

			<!-- ============================================================ -->
			<!-- CONFIG TAB                                                    -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Config'}
				<div class="space-y-4">
					<!-- Reverse proxy upstream -->
					{#if website.app_type === 'reverse-proxy'}
						<div class="rounded-lg border border-gray-700 bg-gray-800 p-5">
							<h3 class="mb-1 text-lg font-semibold text-white">{translate($language, 'wd.config.proxyTitle')}</h3>
							<p class="mb-4 text-sm text-gray-400">{translate($language, 'wd.config.proxyHint')}</p>

							{#if proxyMsg}
								<div class="mb-3 rounded-lg border border-green-700 bg-green-900/50 p-3 text-sm text-green-300">{proxyMsg}</div>
							{/if}
							{#if proxyError}
								<div class="mb-3 rounded-lg border border-red-700 bg-red-900/50 p-3 text-sm text-red-300">{proxyError}</div>
							{/if}

							<div class="grid grid-cols-1 gap-3 sm:grid-cols-6">
								<div class="sm:col-span-2">
									<label for="proxy-scheme" class="mb-1.5 block text-xs font-medium uppercase tracking-wider text-gray-400">{translate($language, 'wd.config.proxyScheme')}</label>
									<select id="proxy-scheme" bind:value={proxyScheme} disabled={proxySaving} class="w-full rounded-lg border border-gray-600 bg-gray-900 px-3 py-2 text-sm text-gray-200 focus:border-blue-500 focus:outline-none focus:ring-2 focus:ring-blue-500/30">
										<option value="http">HTTP</option>
										<option value="https">HTTPS</option>
									</select>
								</div>
								<div class="sm:col-span-2">
									<label for="proxy-host" class="mb-1.5 block text-xs font-medium uppercase tracking-wider text-gray-400">{translate($language, 'wd.config.proxyHost')}</label>
									<input id="proxy-host" type="text" bind:value={proxyHost} disabled={proxySaving} placeholder="127.0.0.1" class="w-full rounded-lg border border-gray-600 bg-gray-900 px-3 py-2 text-sm text-gray-200 placeholder:text-gray-600 focus:border-blue-500 focus:outline-none focus:ring-2 focus:ring-blue-500/30" />
								</div>
								<div class="sm:col-span-2">
									<label for="proxy-port" class="mb-1.5 block text-xs font-medium uppercase tracking-wider text-gray-400">{translate($language, 'wd.config.proxyPort')}</label>
									<input id="proxy-port" type="number" min="1" max="65535" bind:value={proxyPort} disabled={proxySaving} placeholder="3000" class="w-full rounded-lg border border-gray-600 bg-gray-900 px-3 py-2 text-sm text-gray-200 placeholder:text-gray-600 focus:border-blue-500 focus:outline-none focus:ring-2 focus:ring-blue-500/30" />
								</div>
							</div>
							<button onclick={saveProxyUpstream} disabled={proxySaving || !proxyHost.trim() || !proxyPort} class="mt-4 rounded-lg bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-700 disabled:opacity-50">
								{proxySaving ? translate($language, 'wd.config.proxySaving') : translate($language, 'wd.config.proxySave')}
							</button>
						</div>
					{/if}

					<!-- Template Engine: PHP and static sites only; app-proxy and
						reverse-proxy vhosts come from the App/upstream settings. -->
					{#if appTypeUsesPHP(website.app_type) || website.app_type === 'static'}
					<div class="rounded-lg border border-gray-700 bg-gray-800 p-5">
						<div class="mb-1 flex items-center gap-2.5">
							<h3 class="text-lg font-semibold text-white">{translate($language, 'wd.config.template_title')}</h3>
							<span class="rounded-full bg-blue-900/50 px-2.5 py-0.5 text-[11px] font-semibold text-blue-300">
								{effectiveProfileLabel}
							</span>
						</div>
						<p class="mb-4 text-sm text-gray-400">
							{translate($language, 'wd.config.template_hint')}
						</p>

						<div class="flex flex-wrap items-start gap-3">
							<div class="min-w-56 flex-1">
								<label for="nginx-profile" class="mb-1.5 block text-xs font-medium uppercase tracking-wider text-gray-400">{translate($language, 'wd.config.template')}</label>
								<select
									id="nginx-profile"
									bind:value={profileChoice}
									disabled={profileSaving}
									class="w-full rounded-lg border border-gray-600 bg-gray-900 px-3 py-2 text-sm text-gray-200 focus:border-blue-500 focus:outline-none focus:ring-2 focus:ring-blue-500/30"
								>
									{#each profileOptions as opt}
										<option value={opt.value}>{translate($language, opt.label)}</option>
									{/each}
								</select>
								{#if selectedProfileDescription}
									<p class="mt-2 text-xs leading-5 text-gray-500">{selectedProfileDescription}</p>
								{/if}
							</div>
							<button
								onclick={applyNginxProfile}
								disabled={profileSaving || (website.nginx_profile || '') === profileChoice}
								class="mt-6 cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-40"
							>
								{profileSaving ? translate($language, 'wd.config.applying') : translate($language, 'wd.config.apply')}
							</button>
						</div>
					</div>
					{/if}

					<!-- Owner-editable, validated custom rules -->
					<WebsiteNginxCustomRules websiteID={website.id} canEdit={canUpdateWebsite} onsaved={loadConfig} />

					<!-- Manual editor -->
					<div class="rounded-lg border border-gray-700 bg-gray-800 p-5">
						<div class="mb-3 flex flex-wrap items-center justify-between gap-2">
							<h3 class="text-lg font-semibold text-white">{translate($language, 'wd.config.nginx_title')}</h3>
							<div class="flex rounded-lg border border-gray-700 p-0.5">
								<button
									type="button"
									onclick={() => switchConfigVariant('http')}
									class="cursor-pointer rounded-md px-3 py-1 text-xs font-medium transition {configVariant === 'http' ? 'bg-blue-600 text-white' : 'text-gray-400 hover:text-gray-200'}"
								>
									HTTP
								</button>
								<button
									type="button"
									onclick={() => switchConfigVariant('ssl')}
									class="cursor-pointer rounded-md px-3 py-1 text-xs font-medium transition {configVariant === 'ssl' ? 'bg-blue-600 text-white' : 'text-gray-400 hover:text-gray-200'}"
								>
									HTTPS
								</button>
							</div>
						</div>

						{#if configError}
							<div class="mb-2 text-red-400 text-sm">{configError}</div>
						{/if}
						{#if configSaveMsg}
							<div class="mb-2 text-green-400 text-sm">
								{configSaveMsg}
								<button onclick={() => (configSaveMsg = '')} class="ml-2 hover:underline cursor-pointer">{translate($language, 'wd.dismiss')}</button>
							</div>
						{/if}

						{#if configLoading}
							<div class="text-gray-400 text-sm">{translate($language, 'wd.config.loading')}</div>
						{:else if configVariant === 'ssl' && !configExists}
							<div class="rounded-lg border border-yellow-700 bg-yellow-900/30 p-3 text-sm text-yellow-300">{translate($language, 'wd.config.ssl_missing')}</div>
						{:else}
							<textarea
								bind:value={configContent}
								rows={20}
								readonly={!isAdmin}
								class="w-full bg-gray-950 border border-gray-700 rounded p-3 text-gray-300 text-sm font-mono resize-y focus:outline-none focus:ring-2 focus:ring-blue-500 {isAdmin ? '' : 'opacity-80'}"
							></textarea>
							{#if !isAdmin}
								<p class="mt-2 text-xs text-gray-400">{translate($language, 'wd.config.admin_only')}</p>
							{/if}
							<div class="mt-2 flex gap-2">
								{#if isAdmin}
									<button
										onclick={saveConfig}
										class="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white text-sm font-medium rounded transition-colors cursor-pointer"
									>
										{translate($language, 'wd.config.save')}
									</button>
								{/if}
								<button
									onclick={loadConfig}
									class="px-4 py-2 bg-gray-700 hover:bg-gray-600 text-gray-300 text-sm rounded transition-colors cursor-pointer"
								>
									{translate($language, 'wd.reload')}
								</button>
							</div>
						{/if}
					</div>
				</div>

			<!-- ============================================================ -->
			<!-- DOMAINS TAB                                                   -->
			<!-- ============================================================ -->
			{:else if activeTab === 'Domains'}
				<div class="bg-gray-800 rounded-lg border border-gray-700 p-5">
					<h3 class="text-lg font-semibold text-white mb-3">{translate($language, 'wd.domains.title')}</h3>

					{#if website.domains && website.domains.length > 0}
						<div class="space-y-2 mb-4">
							{#each website.domains as domain}
								<div class="flex items-center justify-between p-3 bg-gray-900 rounded-lg">
									<div class="flex items-center gap-3">
										<span class="text-sm text-gray-200">{domain.name}</span>
										<span class="inline-block px-2 py-0.5 rounded text-xs font-medium {domainTypeBadgeClass(domain.type)}">
											{domain.type}
										</span>
									</div>
										{#if domain.type === 'primary' && canUpdateWebsite && website.status === 'active'}
											<button
												type="button"
												onclick={() => (showChangeDomain = true)}
												class="px-2.5 py-1 bg-gray-700 hover:bg-gray-600 text-gray-200 text-xs rounded transition-colors cursor-pointer"
											>
												{translate($language, 'wdom.button')}
											</button>
										{/if}
										{#if domain.type !== 'primary'}
											<button
												onclick={() => removeDomain(domain.id)}
												class="px-2.5 py-1 bg-red-600 hover:bg-red-700 text-white text-xs rounded transition-colors cursor-pointer"
											>
												{translate($language, 'wd.remove')}
											</button>
										{/if}
									</div>
								{/each}
							</div>
						{:else}
							<p class="text-sm text-gray-400 mb-4">{translate($language, 'wd.domains.empty')}</p>
						{/if}

						<!-- Add Domain Form -->
						<div class="flex flex-wrap items-end gap-3">
							<div>
								<label for="add-domain-name" class="block text-sm text-gray-400 mb-1">{translate($language, 'wd.domains.name')}</label>
							<input
								id="add-domain-name"
								type="text"
								bind:value={addDomainName}
								placeholder="sub.example.com"
								class="px-3 py-2 bg-gray-900 border border-gray-600 rounded text-gray-200 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500"
							/>
						</div>
						<div>
							<label for="add-domain-type" class="block text-sm text-gray-400 mb-1">{translate($language, 'wd.type')}</label>
							<select
								id="add-domain-type"
								bind:value={addDomainType}
								class="px-3 py-2 bg-gray-900 border border-gray-600 rounded text-gray-200 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500"
							>
								<option value="alias">{translate($language, 'wd.domains.alias')}</option>
								<option value="subdomain">{translate($language, 'wd.domains.subdomain')}</option>
							</select>
						</div>
						<button
							onclick={addDomain}
							disabled={addingDomain || !addDomainName.trim()}
							class="px-4 py-2 bg-blue-600 hover:bg-blue-700 disabled:opacity-50 text-white text-sm font-medium rounded transition-colors cursor-pointer"
						>
							{addingDomain ? translate($language, 'wd.adding') : translate($language, 'wd.domains.add')}
						</button>
					</div>
				</div>
			{/if}
		</div>
	{/if}
</div>

{#if showChangeDomain && website}
	<WebsiteChangeDomainModal
		websiteID={website.id}
		currentDomain={website.domain}
		sslEnabled={website.ssl_enabled}
		onclose={() => (showChangeDomain = false)}
		onchanged={async () => { showChangeDomain = false; await loadWebsite(); }}
	/>
{/if}

<!-- Command confirmation modal -->
{#if pendingCommand}
	<div
		class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-sm"
		role="dialog"
		aria-modal="true"
		aria-label={translate($language, 'wd.cmd.confirm_label')}
	>
		<div class="w-full max-w-md rounded-2xl border border-gray-700 bg-gray-800 p-5 shadow-2xl">
			<div class="flex items-start gap-3">
				<span
					class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl {pendingCommand.danger
						? 'bg-red-500/10 text-red-400'
						: 'bg-blue-500/10 text-blue-400'}"
				>
					<svg class="h-5 w-5" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5" aria-hidden="true">
						{#if pendingCommand.danger}
							<path stroke-linecap="round" stroke-linejoin="round" d="M12 9v3.75m-9.303 3.376c-.866 1.5.217 3.374 1.948 3.374h14.71c1.73 0 2.813-1.874 1.948-3.374L13.949 3.378c-.866-1.5-3.032-1.5-3.898 0L2.697 16.126zM12 15.75h.007v.008H12v-.008z" />
						{:else}
							<path stroke-linecap="round" stroke-linejoin="round" d="M6.75 7.5l3 2.25-3 2.25m4.5 0h3m-9 8.25h13.5A2.25 2.25 0 0021 18V6a2.25 2.25 0 00-2.25-2.25H5.25A2.25 2.25 0 003 6v12a2.25 2.25 0 002.25 2.25z" />
						{/if}
					</svg>
				</span>
				<div class="min-w-0">
					<h4 class="text-base font-semibold text-white">
						{pendingCommand.danger ? translate($language, 'wd.cmd.danger_title') : translate($language, 'wd.cmd.title')}
					</h4>
					<p class="mt-1 text-sm text-gray-400">
						{#if pendingCommand.danger}
							{translate($language, 'wd.cmd.danger_body')}
						{:else}
							{translate($language, 'wd.cmd.runs_as')} <span class="font-mono text-gray-300">{website?.web_user}</span>.
						{/if}
						{translate($language, 'wd.cmd.auto_reload')}
					</p>
				</div>
			</div>

			<pre class="mt-3 overflow-x-auto rounded-lg border border-gray-700 bg-gray-950 p-3 font-mono text-xs text-gray-200">{pendingCommand.command}</pre>

			<div class="mt-4 flex justify-end gap-2">
				<button
					type="button"
					onclick={() => (pendingCommand = null)}
					disabled={commandConfirmBusy}
					class="cursor-pointer rounded-lg bg-gray-700 px-3.5 py-2 text-sm font-medium text-gray-200 transition hover:bg-gray-600 disabled:opacity-50"
				>
					{translate($language, 'wd.cancel')}
				</button>
				<button
					type="button"
					onclick={confirmRunCommand}
					disabled={commandConfirmBusy}
					class="cursor-pointer rounded-lg px-3.5 py-2 text-sm font-semibold text-white transition disabled:opacity-50 {pendingCommand.danger
						? 'bg-red-600 hover:bg-red-700'
						: 'bg-blue-600 hover:bg-blue-700'}"
				>
					{commandConfirmBusy ? translate($language, 'wd.cmd.starting') : pendingCommand.danger ? translate($language, 'wd.cmd.yes_run') : translate($language, 'wd.cmd.run')}
				</button>
			</div>
		</div>
	</div>
{/if}

<!-- Command progress modal -->
{#if commandTaskId && showCommandModal}
	<div
		class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-sm"
		role="dialog"
		aria-modal="true"
		aria-label={translate($language, 'wd.cmd.progress_title')}
	>
		<div class="w-full max-w-3xl rounded-2xl border border-gray-700 bg-gray-800 p-5 shadow-2xl">
			<div class="flex items-center justify-between gap-3">
				<h4 class="text-base font-semibold text-white">{translate($language, 'wd.cmd.progress_title')}</h4>
				<button
					type="button"
					onclick={() => (showCommandModal = false)}
					class="cursor-pointer rounded-lg p-1.5 text-gray-400 transition hover:bg-white/5 hover:text-white"
					aria-label={translate($language, 'wd.cmd.progress_close')}
				>
					<svg class="h-5 w-5" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
						<path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M6 18L18 6M6 6l12 12" />
					</svg>
				</button>
			</div>
			<p class="mt-1 text-xs leading-relaxed text-gray-500">{translate($language, 'wd.cmd.progress_hint')}</p>
			<div class="mt-4 rounded-xl border border-gray-700 bg-gray-900/40 p-4">
				<TaskProgress
					bind:taskId={commandTaskId}
					storageKey="cmd-task-{website?.id}"
					onComplete={(task) => {
						// Reload only on success so every section reflects the
						// post-command state. On failure the output stays put so
						// the error can be read; the user dismisses it by hand.
						if (task?.status === 'completed') {
							setTimeout(() => window.location.reload(), 800);
						}
					}}
				/>
			</div>
		</div>
	</div>
{/if}

{#if deployConfirmOpen && website}
	<Modal title={translate($language, 'wd.deploy.confirm_title')} onclose={() => (deployConfirmOpen = false)} size="lg" closeLabel={translate($language, 'wd.cancel')}>
		<div class="space-y-4 text-sm text-gray-300">
			<dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 rounded-lg bg-gray-900/60 px-3 py-2 text-xs">
				<dt class="text-gray-500">{translate($language, 'wd.deploy.repo_url')}</dt>
				<dd class="truncate font-mono text-gray-200" title={repoUrl}>{repoUrl}</dd>
				<dt class="text-gray-500">{translate($language, 'wd.branch')}</dt>
				<dd class="font-mono text-gray-200">{repoBranch || 'main'}</dd>
			</dl>
			<div>
				<p class="mb-2 text-xs font-semibold uppercase tracking-wider text-gray-400">{translate($language, 'wd.deploy.confirm_steps')}</p>
				<ol class="space-y-1.5">
					{#each deploySteps as step, i (step.key)}
						<li class="flex gap-2.5">
							<span class="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold {step.warn ? 'bg-yellow-900/60 text-yellow-200' : 'bg-gray-700 text-gray-200'}">{i + 1}</span>
							<span class={step.warn ? 'text-yellow-200' : ''}>{stepText(step)}</span>
						</li>
					{/each}
				</ol>
			</div>
			<p class="rounded-lg border border-gray-700 bg-gray-900/40 px-3 py-2 text-xs text-gray-400">{translate($language, 'wd.deploy.confirm_not_included')}</p>
		</div>
		{#snippet footer()}
			<button type="button" onclick={() => (deployConfirmOpen = false)} class="cursor-pointer rounded-lg border border-gray-600 bg-gray-700 px-4 py-2 text-sm font-medium text-gray-200 transition hover:bg-gray-600">
				{translate($language, 'wd.cancel')}
			</button>
			<button type="button" onclick={deployNow} disabled={deploying} class="cursor-pointer rounded-lg bg-green-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-green-700 disabled:opacity-50">
				{translate($language, 'wd.deploy.now')}
			</button>
		{/snippet}
	</Modal>
{/if}

{#if protectionReportOpen && protectionReport}
	<Modal title={translate($language, 'wd.prot.report_modal_title').replace('{hours}', String(protectionReport.hours))} onclose={() => (protectionReportOpen = false)} size="lg" closeLabel={translate($language, 'wd.cancel')}>
		<div class="space-y-4 text-sm">
			<div class="grid grid-cols-3 gap-2">
				<div class="rounded-lg bg-gray-900/60 px-3 py-2"><p class="text-lg font-semibold tabular-nums text-red-400">{protectionReport.waf_blocked}</p><p class="text-[11px] text-gray-400">{translate($language, 'wd.prot.report_waf_blocked')}</p></div>
				<div class="rounded-lg bg-gray-900/60 px-3 py-2"><p class="text-lg font-semibold tabular-nums text-yellow-400">{protectionReport.dos_limited}</p><p class="text-[11px] text-gray-400">{translate($language, 'wd.prot.report_dos_limited')}</p></div>
				<div class="rounded-lg bg-gray-900/60 px-3 py-2"><p class="text-lg font-semibold tabular-nums text-gray-100">{protectionReport.waf_detected}</p><p class="text-[11px] text-gray-400">{translate($language, 'wd.prot.report_waf_detected')}</p></div>
			</div>
			<div class="grid gap-4 sm:grid-cols-2">
				<div>
					<p class="mb-1.5 text-xs font-semibold uppercase tracking-wider text-gray-400">{translate($language, 'wd.prot.report_top_ips')}</p>
					{#if protectionReport.top_ips.length === 0}<p class="text-xs text-gray-500">—</p>{/if}
					{#each protectionReport.top_ips as ip (ip.key)}
						<div class="flex justify-between gap-2 py-0.5 text-xs"><span class="truncate font-mono text-gray-200">{ip.key}</span><span class="tabular-nums text-gray-400">{ip.count}</span></div>
					{/each}
				</div>
				<div>
					<p class="mb-1.5 text-xs font-semibold uppercase tracking-wider text-gray-400">{translate($language, 'wd.prot.report_top_rules')}</p>
					{#if protectionReport.top_rules.length === 0}<p class="text-xs text-gray-500">—</p>{/if}
					{#each protectionReport.top_rules as rule (rule.key)}
						<div class="flex items-center justify-between gap-2 py-0.5 text-xs">
							<span class="truncate text-gray-200" title={rule.label}><span class="font-mono text-gray-400">{rule.key}</span> {rule.label ?? ''}</span>
							<span class="flex shrink-0 items-center gap-2">
								<span class="tabular-nums text-gray-400">{rule.count}</span>
								{#if canManageProtection && siteProtection?.waf}
									{#if (siteProtection.excluded_rules ?? []).includes(rule.key)}
										<span class="text-[10px] text-green-400">{translate($language, 'wd.prot.rules_excluded')}</span>
									{:else if isScoringRule(rule.key)}
										<span class="text-[10px] text-gray-500" title={translate($language, 'wd.prot.rules_scoring_hint')}>{translate($language, 'wd.prot.rules_scoring')}</span>
									{:else}
										<button type="button" onclick={() => excludeRule(rule.key)} disabled={rulesBusy} title={translate($language, 'wd.prot.rules_exclude_hint')} class="cursor-pointer rounded border border-gray-600 px-1.5 py-0.5 text-[10px] text-gray-300 hover:border-yellow-500 hover:text-yellow-300 disabled:opacity-50">{translate($language, 'wd.prot.rules_exclude')}</button>
									{/if}
								{/if}
							</span>
						</div>
					{/each}
				</div>
			</div>
			<div>
				<p class="mb-1.5 text-xs font-semibold uppercase tracking-wider text-gray-400">{translate($language, 'wd.prot.report_recent')}</p>
				{#if protectionReport.recent.length === 0}
					<p class="text-xs text-gray-500">{translate($language, 'wd.prot.report_empty')}</p>
				{:else}
					<div class="max-h-72 divide-y divide-gray-700/60 overflow-y-auto rounded-lg border border-gray-700">
						{#each protectionReport.recent as event, i (i)}
							<div class="px-3 py-2 text-xs">
								<div class="flex flex-wrap items-center gap-2">
									<span class="rounded px-1.5 py-0.5 text-[10px] font-semibold {event.kind === 'waf_blocked' ? 'bg-red-900/60 text-red-200' : event.kind === 'dos_limited' ? 'bg-yellow-900/50 text-yellow-200' : 'bg-gray-700 text-gray-200'}">{translate($language, `wd.prot.kind.${event.kind}`)}</span>
									<span class="font-mono text-gray-300">{event.ip}</span>
									<span class="ml-auto text-gray-500">{new Date(event.time).toLocaleString()}</span>
								</div>
								<p class="mt-1 truncate font-mono text-gray-400" title={event.request}>{event.request}</p>
								{#if event.message}<p class="mt-0.5 truncate text-gray-500" title={event.message}>{event.rule_id} · {event.message}</p>{/if}
							</div>
						{/each}
					</div>
				{/if}
			</div>
			<p class="text-[11px] text-gray-500">{translate($language, 'wd.prot.report_source')}</p>
		</div>
	</Modal>
{/if}

{#if logClearTarget}
	<Modal title={translate($language, 'wd.logs.clear_title')} onclose={() => (logClearTarget = '')} busy={logClearing} closeLabel={translate($language, 'wd.cancel')}>
		<div class="space-y-3 text-sm text-gray-300">
			<p>
				{translate($language, logClearTarget === 'all' ? 'wd.logs.clear_body_all' : 'wd.logs.clear_body_one')
					.replace('{log}', logClearTarget === 'access' ? 'access.log' : 'error.log')
					.replace('{size}', formatBytes(logClearTarget === 'all' ? logsTotalSize : logSize(logClearTarget)))}
			</p>
			<p class="text-xs text-gray-400">{translate($language, 'wd.logs.clear_note')}</p>
		</div>
		{#snippet footer()}
			<button type="button" onclick={() => (logClearTarget = '')} disabled={logClearing} class="cursor-pointer rounded-lg border border-gray-600 bg-gray-700 px-4 py-2 text-sm font-medium text-gray-200 transition hover:bg-gray-600 disabled:opacity-50">
				{translate($language, 'wd.cancel')}
			</button>
			<button type="button" onclick={clearLogs} disabled={logClearing} class="cursor-pointer rounded-lg bg-red-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-red-700 disabled:opacity-50">
				{logClearing ? translate($language, 'wd.logs.clearing') : translate($language, 'wd.logs.clear_confirm')}
			</button>
		{/snippet}
	</Modal>
{/if}

{#if nodeRemoveConfirm && nodeRuntime}
	<Modal title={translate($language, 'wd.node.remove_title')} onclose={() => (nodeRemoveConfirm = false)} closeLabel={translate($language, 'wd.cancel')}>
		<div class="space-y-3 text-sm text-gray-300">
			<p>{translate($language, 'wd.node.remove_body')}</p>
			<ul class="list-disc space-y-1.5 pl-5 text-xs text-gray-400">
				<li>{translate($language, 'wd.node.remove_builds')}</li>
				<li>{translate($language, 'wd.node.remove_reinstall')}</li>
			</ul>
		</div>
		{#snippet footer()}
			<button type="button" onclick={() => (nodeRemoveConfirm = false)} class="cursor-pointer rounded-lg border border-gray-600 bg-gray-700 px-4 py-2 text-sm font-medium text-gray-200 transition hover:bg-gray-600">
				{translate($language, 'wd.cancel')}
			</button>
			<button type="button" onclick={removeNodeRuntime} class="cursor-pointer rounded-lg bg-red-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-red-700">
				{translate($language, 'wd.node.remove')}
			</button>
		{/snippet}
	</Modal>
{/if}

{#if nodeSwitchConfirm && nodeRuntime}
	<Modal title={translate($language, 'wd.node.switch_title').replace('{from}', nodeRuntime.selected_version).replace('{to}', nodeRuntimeChoice)} onclose={() => (nodeSwitchConfirm = false)} closeLabel={translate($language, 'wd.cancel')}>
		<ul class="list-disc space-y-1.5 pl-5 text-sm text-gray-300">
			<li>{translate($language, 'wd.node.switch_restart')}</li>
			<li>{translate($language, 'wd.node.switch_modules')}</li>
			<li>{translate($language, 'wd.node.switch_rollback')}</li>
		</ul>
		{#snippet footer()}
			<button type="button" onclick={() => (nodeSwitchConfirm = false)} class="cursor-pointer rounded-lg border border-gray-600 bg-gray-700 px-4 py-2 text-sm font-medium text-gray-200 transition hover:bg-gray-600">
				{translate($language, 'wd.cancel')}
			</button>
			<button type="button" onclick={() => { nodeSwitchConfirm = false; void installNodeRuntime(); }} class="cursor-pointer rounded-lg bg-blue-600 px-4 py-2 text-sm font-semibold text-white transition hover:bg-blue-700">
				{translate($language, 'wd.node.switch_to').replace('{version}', nodeRuntimeChoice)}
			</button>
		{/snippet}
	</Modal>
{/if}
