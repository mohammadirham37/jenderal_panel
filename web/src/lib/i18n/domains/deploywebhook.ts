// Domain dictionary: see ../index.ts for how these merge into the global lookup.
// Fill both `en` and `id` — TypeScript enforces that `id` has exactly the keys of `en`.
// Owns key prefix: `dwh.` (auto-deploy webhook card on the website Deployment tab).

const en = {
	'dwh.title': 'Auto deploy on push (webhook)',
	'dwh.subtitle': 'Your Git host calls this URL after every push and the panel deploys the branch automatically.',
	'dwh.active': 'Active: pushes to {branch} of {repo} deploy this site.',
	'dwh.inactive': 'Off: pushes do not deploy this site.',
	'dwh.url': 'Webhook URL',
	'dwh.secret': 'Secret (shown once)',
	'dwh.secretHint': 'Only shown now. Copy it into your Git host; to get a new one, regenerate the secret.',
	'dwh.copy': 'Copy',
	'dwh.copied': 'Copied',
	'dwh.enable': 'Enable webhook',
	'dwh.enableHint': 'Uses the repository URL and branch above.',
	'dwh.needRepo': 'Fill in the repository URL and branch above first.',
	'dwh.regenerate': 'Regenerate secret',
	'dwh.regenerateConfirm': 'Regenerate the secret? The current one stops working until you update it in your Git host.',
	'dwh.update': 'Apply repository & branch',
	'dwh.updateHint': 'The repository or branch above differs from the webhook. Applying it also generates a new secret.',
	'dwh.disable': 'Disable',
	'dwh.disableConfirm': 'Disable the webhook? Pushes will no longer deploy this site.',
	'dwh.yes': 'Yes',
	'dwh.cancel': 'Cancel',
	'dwh.enabledToast': 'Webhook enabled: copy the secret now',
	'dwh.disabledToast': 'Webhook disabled',
	'dwh.failed': 'Could not update the webhook',
	'dwh.howTo': 'How to add it to {provider}',
	'dwh.github':
		'Repository → Settings → Webhooks → Add webhook. Payload URL: the webhook URL. Content type: application/json. Secret: the secret. Events: "Just the push event".',
	'dwh.gitlab':
		'Project → Settings → Webhooks → Add new webhook. URL: the webhook URL. Secret token: the secret. Trigger: Push events.',
	'dwh.bitbucket':
		'Repository settings → Webhooks → Add webhook. URL: the webhook URL. Secret: the secret. Triggers: Repository push.',
	'dwh.custom': 'Send a POST to the webhook URL with the secret in the X-Deploy-Token header:',
	'dwh.branchNote': 'Pushes to other branches and tags are ignored. A test delivery ("ping") is answered without deploying.',
	'dwh.reachNote':
		'The Git host must reach this URL over the internet. Use the panel domain with a valid certificate; with a self-signed certificate, disable SSL verification in the webhook settings.'
};

const id: Record<keyof typeof en, string> = {
	'dwh.title': 'Deploy otomatis saat push (webhook)',
	'dwh.subtitle': 'Git host memanggil URL ini setiap kali ada push, lalu panel men-deploy branch-nya secara otomatis.',
	'dwh.active': 'Aktif: push ke {branch} di {repo} akan men-deploy situs ini.',
	'dwh.inactive': 'Nonaktif: push tidak men-deploy situs ini.',
	'dwh.url': 'URL webhook',
	'dwh.secret': 'Secret (hanya ditampilkan sekali)',
	'dwh.secretHint': 'Hanya ditampilkan sekarang. Salin ke Git host Anda; untuk mendapatkan yang baru, buat ulang secret.',
	'dwh.copy': 'Salin',
	'dwh.copied': 'Tersalin',
	'dwh.enable': 'Aktifkan webhook',
	'dwh.enableHint': 'Memakai URL repository dan branch di atas.',
	'dwh.needRepo': 'Isi URL repository dan branch di atas terlebih dahulu.',
	'dwh.regenerate': 'Buat ulang secret',
	'dwh.regenerateConfirm': 'Buat ulang secret? Secret lama langsung tidak berlaku sampai Anda memperbaruinya di Git host.',
	'dwh.update': 'Terapkan repository & branch',
	'dwh.updateHint': 'Repository atau branch di atas berbeda dari webhook. Menerapkannya juga membuat secret baru.',
	'dwh.disable': 'Nonaktifkan',
	'dwh.disableConfirm': 'Nonaktifkan webhook? Push tidak akan lagi men-deploy situs ini.',
	'dwh.yes': 'Ya',
	'dwh.cancel': 'Batal',
	'dwh.enabledToast': 'Webhook aktif: salin secret sekarang',
	'dwh.disabledToast': 'Webhook dinonaktifkan',
	'dwh.failed': 'Gagal memperbarui webhook',
	'dwh.howTo': 'Cara memasang di {provider}',
	'dwh.github':
		'Repository → Settings → Webhooks → Add webhook. Payload URL: URL webhook. Content type: application/json. Secret: secret di atas. Events: "Just the push event".',
	'dwh.gitlab':
		'Project → Settings → Webhooks → Add new webhook. URL: URL webhook. Secret token: secret di atas. Trigger: Push events.',
	'dwh.bitbucket':
		'Repository settings → Webhooks → Add webhook. URL: URL webhook. Secret: secret di atas. Triggers: Repository push.',
	'dwh.custom': 'Kirim POST ke URL webhook dengan secret di header X-Deploy-Token:',
	'dwh.branchNote': 'Push ke branch lain dan tag diabaikan. Kiriman tes ("ping") dijawab tanpa men-deploy.',
	'dwh.reachNote':
		'Git host harus bisa menjangkau URL ini lewat internet. Gunakan domain panel dengan sertifikat valid; jika sertifikatnya self-signed, matikan verifikasi SSL di pengaturan webhook.'
};

export const dict = { en, id };
