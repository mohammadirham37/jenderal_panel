// Domain dictionary: see ../index.ts for how these merge into the global lookup.
// Fill both `en` and `id` — TypeScript enforces that `id` has exactly the keys of `en`.
// Owns key prefix: `apprst.` (restart access card on the website App tab).

const en = {
	'apprst.title': 'Restart access',
	'apprst.subtitle': 'Let the app be restarted outside the panel, without root access.',
	'apprst.loadFailed': 'Could not load restart access',
	'apprst.retry': 'Retry',
	'apprst.sshTitle': 'Allow the SSH user to restart the app',
	'apprst.sshHint':
		'Installs a sudo rule for the SSH account {user} that allows only these two commands for this site, validated with visudo. Nothing else, no general sudo.',
	'apprst.sshNoUser': 'This site has no owner with an SSH account yet.',
	'apprst.sshActive': 'Active: {user} can run:',
	'apprst.journalOff': 'Recording SSH restarts in the activity log is turned off (setting app_restart.journal_watch).',
	'apprst.journalLarge':
		'The systemd journal on this server is {size}; reading it is slow on small servers. Consider SystemMaxUse=200M in /etc/systemd/journald.conf (the panel does not change it).',
	'apprst.sshPending': 'Turned on, but not active yet:',
	'apprst.sshOnToast': 'SSH restart access saved',
	'apprst.sshOffToast': 'SSH restart access removed',
	'apprst.saveFailed': 'Could not save restart access',
	'apprst.tokenTitle': 'Restart token for deploy scripts',
	'apprst.tokenHint': 'POST to the restart hook with this token to restart the app. Only a hash is stored: copy the token now, it is shown once.',
	'apprst.tokenSet': 'Token created {date}.',
	'apprst.tokenNone': 'No token: the restart hook is disabled.',
	'apprst.tokenGenerate': 'Generate token',
	'apprst.tokenRegenerate': 'Regenerate',
	'apprst.tokenRegenerateConfirm': 'Regenerate the token? The current token stops working immediately.',
	'apprst.tokenRevoke': 'Revoke',
	'apprst.tokenRevokeConfirm': 'Revoke the token? Scripts using it can no longer restart the app.',
	'apprst.tokenNew': 'New token (shown once):',
	'apprst.tokenExample': 'Example:',
	'apprst.copy': 'Copy',
	'apprst.copied': 'Copied',
	'apprst.tokenFailed': 'Could not update the token',
	'apprst.yes': 'Yes',
	'apprst.cancel': 'Cancel',
	'apprst.logged': 'Every restart (SSH, token or panel) is recorded in the activity log.'
};

const id: Record<keyof typeof en, string> = {
	'apprst.title': 'Akses restart',
	'apprst.subtitle': 'Izinkan aplikasi di-restart dari luar panel, tanpa akses root.',
	'apprst.loadFailed': 'Gagal memuat akses restart',
	'apprst.retry': 'Coba lagi',
	'apprst.sshTitle': 'Izinkan user SSH me-restart aplikasi',
	'apprst.sshHint':
		'Memasang aturan sudo untuk akun SSH {user} yang hanya mengizinkan dua perintah ini untuk situs ini, divalidasi dengan visudo. Tidak ada perintah lain, tanpa sudo umum.',
	'apprst.sshNoUser': 'Situs ini belum punya pemilik dengan akun SSH.',
	'apprst.sshActive': 'Aktif: {user} dapat menjalankan:',
	'apprst.journalOff': 'Pencatatan restart lewat SSH ke log aktivitas sedang dimatikan (pengaturan app_restart.journal_watch).',
	'apprst.journalLarge':
		'Journal systemd di server ini berukuran {size}; membacanya lambat di server kecil. Pertimbangkan SystemMaxUse=200M di /etc/systemd/journald.conf (panel tidak mengubahnya).',
	'apprst.sshPending': 'Sudah dinyalakan, tetapi belum aktif:',
	'apprst.sshOnToast': 'Akses restart SSH disimpan',
	'apprst.sshOffToast': 'Akses restart SSH dihapus',
	'apprst.saveFailed': 'Gagal menyimpan akses restart',
	'apprst.tokenTitle': 'Token restart untuk skrip deploy',
	'apprst.tokenHint': 'Kirim POST ke restart hook dengan token ini untuk me-restart aplikasi. Panel hanya menyimpan hash-nya: salin token sekarang, token hanya ditampilkan sekali.',
	'apprst.tokenSet': 'Token dibuat {date}.',
	'apprst.tokenNone': 'Belum ada token: restart hook nonaktif.',
	'apprst.tokenGenerate': 'Buat token',
	'apprst.tokenRegenerate': 'Buat ulang',
	'apprst.tokenRegenerateConfirm': 'Buat ulang token? Token lama langsung tidak berlaku.',
	'apprst.tokenRevoke': 'Cabut',
	'apprst.tokenRevokeConfirm': 'Cabut token? Skrip yang memakainya tidak bisa lagi me-restart aplikasi.',
	'apprst.tokenNew': 'Token baru (hanya ditampilkan sekali):',
	'apprst.tokenExample': 'Contoh:',
	'apprst.copy': 'Salin',
	'apprst.copied': 'Tersalin',
	'apprst.tokenFailed': 'Gagal memperbarui token',
	'apprst.yes': 'Ya',
	'apprst.cancel': 'Batal',
	'apprst.logged': 'Setiap restart (SSH, token, atau panel) dicatat di log aktivitas.'
};

export const dict = { en, id };
