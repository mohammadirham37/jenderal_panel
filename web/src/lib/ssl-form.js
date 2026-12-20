/**
 * @param {{ id: string, domain: string, domains?: { name: string }[] }[]} websites
 * @param {string} websiteID
 * @returns {string[]}
 */
export function domainsForWebsite(websites, websiteID) {
	const website = websites.find((item) => item.id === websiteID);
	if (!website) return [];
	return [
		...new Set(
			[website.domain, ...(website.domains || []).map((domain) => domain.name)].filter(Boolean)
		)
	];
}

/**
 * @param {'letsencrypt' | 'custom'} mode
 * @param {{ websiteId: string, domain: string, certificatePEM: string, privateKeyPEM: string, chainPEM?: string }} values
 */
export function buildSSLInstallRequest(mode, values) {
	const base = {
		website_id: values.websiteId,
		domain: values.domain.trim()
	};
	if (mode === 'custom') {
		return {
			path: '/api/v1/ssl/custom',
			body: {
				...base,
				certificate_pem: values.certificatePEM,
				private_key_pem: values.privateKeyPEM,
				chain_pem: values.chainPEM || ''
			}
		};
	}
	return { path: '/api/v1/ssl/issue', body: base };
}

/**
 * @param {'letsencrypt' | 'custom'} mode
 * @param {string} websiteID
 * @param {{ domain: string, certificatePEM?: string, privateKeyPEM?: string, chainPEM?: string, wildcard?: boolean, cfToken?: string, hsts?: boolean }} values
 */
export function buildWebsiteSSLInstallRequest(mode, websiteID, values) {
	const operationAPI = websiteOperationAPI(websiteID);
	/** @type {{ domain: string, hsts?: boolean }} */
	const body = { domain: values.domain.trim() };
	// Only sent when ticked: leaving it unticked keeps the site's current
	// HSTS choice (a renewal never turns HSTS off).
	if (values.hsts) body.hsts = true;

	if (mode === 'custom') {
		return {
			path: operationAPI.sslCustom,
			body: {
				...body,
				certificate_pem: values.certificatePEM || '',
				private_key_pem: values.privateKeyPEM || '',
				chain_pem: values.chainPEM || ''
			}
		};
	}

	if (values.wildcard) {
		return {
			path: operationAPI.sslIssue,
			body: {
				...body,
				wildcard: true,
				dns_provider: 'cloudflare',
				dns_token: values.cfToken || ''
			}
		};
	}

	return { path: operationAPI.sslIssue, body };
}

/**
 * @param {{ status?: string, error_message?: string }} certificate
 * @returns {string}
 */
export function certificateInstallError(certificate) {
	if (certificate?.status !== 'failed') return '';
	return certificate.error_message || 'Certificate installation failed';
}
import { websiteOperationAPI } from './website-operations.js';
