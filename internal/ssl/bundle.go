package ssl

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"regexp"
	"strings"

	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// preparedCertificate is custom certificate material rebuilt into the form
// nginx expects: the domain certificate first, then its intermediates in
// issuing order, and the private key on its own.
type preparedCertificate struct {
	CertificatePEM []byte
	PrivateKeyPEM  []byte
	Intermediates  int
	DroppedRoot    bool
	DroppedOthers  int
}

var (
	pemEndMarker   = regexp.MustCompile(`(-----END [A-Z0-9 ]+-----)[ \t]*`)
	pemBeginMarker = regexp.MustCompile(`[ \t]*(-----BEGIN [A-Z0-9 ]+-----)`)
)

// normalizePEMText repairs the usual damage from copying certificate files
// around: CRLF line endings and blocks glued together without a newline
// ("-----END CERTIFICATE----------BEGIN CERTIFICATE-----"), which the PEM
// decoder would otherwise silently stop at.
func normalizePEMText(data []byte) []byte {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = pemEndMarker.ReplaceAllString(text, "$1\n")
	text = pemBeginMarker.ReplaceAllString(text, "\n$1")
	return []byte(text)
}

// prepareCustomCertificate accepts whatever the operator pasted - a lone
// certificate, a full chain in any order, a .pem bundle that also holds the
// private key, a separate CA bundle - and returns the leaf matching the
// private key followed by the intermediates that chain it. Self-signed roots
// are dropped (clients already trust them and nginx should not send them)
// and so are certificates unrelated to the leaf's chain.
func prepareCustomCertificate(inputs ...[]byte) (preparedCertificate, error) {
	var certs []*x509.Certificate
	var keyBlocks []*pem.Block
	seen := map[string]bool{}
	for _, input := range inputs {
		rest := normalizePEMText(input)
		for {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			switch block.Type {
			case "CERTIFICATE", "TRUSTED CERTIFICATE":
				cert, err := x509.ParseCertificate(block.Bytes)
				if err != nil {
					return preparedCertificate{}, model.NewValidationError("one of the certificates could not be read: " + err.Error())
				}
				if !seen[string(cert.Raw)] {
					seen[string(cert.Raw)] = true
					certs = append(certs, cert)
				}
			case "PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY":
				if _, encrypted := block.Headers["DEK-Info"]; encrypted {
					return preparedCertificate{}, encryptedKeyError()
				}
				keyBlocks = append(keyBlocks, block)
			case "ENCRYPTED PRIVATE KEY":
				return preparedCertificate{}, encryptedKeyError()
			case "CERTIFICATE REQUEST", "NEW CERTIFICATE REQUEST":
				// A CSR is not a certificate; ignore it if the real one is there too.
			}
		}
	}
	if len(certs) == 0 {
		return preparedCertificate{}, model.NewValidationError("no certificate found: paste the certificate starting with -----BEGIN CERTIFICATE-----")
	}
	if len(keyBlocks) == 0 {
		return preparedCertificate{}, model.NewValidationError("no private key found: paste the private key starting with -----BEGIN PRIVATE KEY----- (or RSA/EC PRIVATE KEY)")
	}

	var leaf *x509.Certificate
	var keyBlock *pem.Block
	for _, block := range keyBlocks {
		key, err := parsePrivateKey(block)
		if err != nil {
			continue
		}
		for _, cert := range certs {
			if publicKeysEqual(cert.PublicKey, key.Public()) {
				leaf, keyBlock = cert, block
				break
			}
		}
		if leaf != nil {
			break
		}
	}
	if leaf == nil {
		if _, err := parsePrivateKey(keyBlocks[0]); err != nil {
			return preparedCertificate{}, model.NewValidationError("the private key could not be read: " + err.Error())
		}
		return preparedCertificate{}, model.NewValidationError("none of the pasted certificates matches the private key: check that the key is the one generated with this certificate's CSR")
	}

	out := preparedCertificate{}
	var chain bytes.Buffer
	_ = pem.Encode(&chain, &pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
	used := map[*x509.Certificate]bool{leaf: true}
	current := leaf
	for !isSelfSigned(current) {
		issuer := findIssuer(current, certs, used)
		if issuer == nil {
			break
		}
		used[issuer] = true
		if isSelfSigned(issuer) {
			out.DroppedRoot = true
			break
		}
		_ = pem.Encode(&chain, &pem.Block{Type: "CERTIFICATE", Bytes: issuer.Raw})
		out.Intermediates++
		current = issuer
	}
	for _, cert := range certs {
		if !used[cert] {
			if isSelfSigned(cert) {
				out.DroppedRoot = true
			} else {
				out.DroppedOthers++
			}
		}
	}
	out.CertificatePEM = chain.Bytes()
	out.PrivateKeyPEM = pem.EncodeToMemory(&pem.Block{Type: keyBlock.Type, Bytes: keyBlock.Bytes})
	return out, nil
}

func encryptedKeyError() error {
	return model.NewValidationError("the private key is password-protected; remove the password first, e.g. `openssl pkey -in encrypted.key -out private.key`, then paste the new key")
}

func parsePrivateKey(block *pem.Block) (crypto.Signer, error) {
	switch block.Type {
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)
	default:
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		signer, ok := key.(crypto.Signer)
		if !ok {
			return nil, model.NewValidationError("unsupported private key type")
		}
		return signer, nil
	}
}

func publicKeysEqual(a, b crypto.PublicKey) bool {
	switch key := a.(type) {
	case *rsa.PublicKey:
		return key.Equal(b)
	case *ecdsa.PublicKey:
		return key.Equal(b)
	case ed25519.PublicKey:
		return key.Equal(b)
	}
	return false
}

func isSelfSigned(cert *x509.Certificate) bool {
	return bytes.Equal(cert.RawSubject, cert.RawIssuer) && cert.CheckSignatureFrom(cert) == nil
}

// findIssuer returns the unused certificate that signed cert.
func findIssuer(cert *x509.Certificate, certs []*x509.Certificate, used map[*x509.Certificate]bool) *x509.Certificate {
	for _, candidate := range certs {
		if used[candidate] || !bytes.Equal(candidate.RawSubject, cert.RawIssuer) {
			continue
		}
		if cert.CheckSignatureFrom(candidate) == nil {
			return candidate
		}
	}
	return nil
}
