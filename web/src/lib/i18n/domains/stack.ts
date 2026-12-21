// Domain dictionary: see ../index.ts for how these merge into the global lookup.
// Fill both `en` and `id` — TypeScript enforces that `id` has exactly the keys of `en`.
// Owns key prefix: `wst.` (change-technology card on the website Overview tab).

const en = {
	'wst.title': 'Technology',
	'wst.current': 'Currently: {stack}',
	'wst.desc':
		'Switch this website to another technology, for example from Laravel (PHP) to Go. The domain, SSL certificates, database, files and SSH access stay as they are.',
	'wst.change': 'Change technology',
	'wst.target': 'New technology',
	'wst.optNode': 'Node.js',
	'wst.php': 'PHP version',
	'wst.noPhp': 'No PHP version is installed yet.',
	'wst.laravel': 'Laravel version',
	'wst.frontend': 'Frontend',
	'wst.adapter': 'Inertia adapter',
	'wst.node': 'Node.js version',
	'wst.proxyScheme': 'Scheme',
	'wst.proxyHost': 'Upstream host',
	'wst.proxyPort': 'Upstream port',
	'wst.docroot': 'New document root: {path}',
	'wst.whatHappens': 'What happens',
	'wst.keep': 'Files in the site home are not deleted, moved or overwritten.',
	'wst.runtime':
		'The old runtime is retired after nginx serves the new one: PHP-FPM pool, Laravel Octane, or the app service (Go/Node/Python/Deno/Bun).',
	'wst.deploy':
		'No code is installed. Deploy or upload the new application yourself (Deployment or Files tab), then build/start it from the App tab.',
	'wst.goNote': 'Go apps run from the folder with go.mod and must listen on the PORT environment variable.',
	'wst.octaneNote': 'For Octane, switch to Laravel first, then enable Octane from the Octane card.',
	'wst.confirm': 'Change {domain} from {from} to {to}?',
	'wst.confirmDesc': 'The site may show errors until the new application is deployed.',
	'wst.yes': 'Yes, change',
	'wst.cancel': 'Cancel',
	'wst.busy': 'Changing…',
	'wst.done': 'Technology changed to {stack}',
	'wst.failed': 'Could not change the technology',
	'wst.notActive': 'Available once the website is active.'
};

const id: Record<keyof typeof en, string> = {
	'wst.title': 'Teknologi',
	'wst.current': 'Saat ini: {stack}',
	'wst.desc':
		'Ganti teknologi website ini, misalnya dari Laravel (PHP) ke Go. Domain, sertifikat SSL, database, file dan akses SSH tetap seperti semula.',
	'wst.change': 'Ganti teknologi',
	'wst.target': 'Teknologi baru',
	'wst.optNode': 'Node.js',
	'wst.php': 'Versi PHP',
	'wst.noPhp': 'Belum ada versi PHP yang terpasang.',
	'wst.laravel': 'Versi Laravel',
	'wst.frontend': 'Frontend',
	'wst.adapter': 'Adapter Inertia',
	'wst.node': 'Versi Node.js',
	'wst.proxyScheme': 'Skema',
	'wst.proxyHost': 'Host tujuan',
	'wst.proxyPort': 'Port tujuan',
	'wst.docroot': 'Document root baru: {path}',
	'wst.whatHappens': 'Yang terjadi',
	'wst.keep': 'File di home situs tidak dihapus, dipindah atau ditimpa.',
	'wst.runtime':
		'Runtime lama dinonaktifkan setelah nginx melayani yang baru: pool PHP-FPM, Laravel Octane, atau app service (Go/Node/Python/Deno/Bun).',
	'wst.deploy':
		'Tidak ada kode yang dipasang. Deploy atau upload aplikasi baru sendiri (tab Deployment atau Files), lalu build/start dari tab App.',
	'wst.goNote': 'Aplikasi Go dijalankan dari folder yang berisi go.mod dan harus listen di environment variable PORT.',
	'wst.octaneNote': 'Untuk Octane, ganti ke Laravel dulu, lalu aktifkan Octane dari kartu Octane.',
	'wst.confirm': 'Ganti {domain} dari {from} ke {to}?',
	'wst.confirmDesc': 'Situs bisa menampilkan error sampai aplikasi baru di-deploy.',
	'wst.yes': 'Ya, ganti',
	'wst.cancel': 'Batal',
	'wst.busy': 'Mengganti…',
	'wst.done': 'Teknologi diganti ke {stack}',
	'wst.failed': 'Gagal mengganti teknologi',
	'wst.notActive': 'Tersedia setelah website aktif.'
};

export const dict = { en, id };
