package ssl

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

type testChain struct {
	leaf, intermediate, root []byte // PEM
	key                      []byte // PKCS#8 PEM
	rsaKey                   []byte // PKCS#1 PEM of the same key
}

// newTestChain builds root -> intermediate -> leaf, like a commercial CA.
func newTestChain(t *testing.T, domain string) testChain {
	t.Helper()
	now := time.Now()
	issue := func(tmpl, parent *x509.Certificate, pub crypto.PublicKey, signer crypto.Signer) []byte {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rootTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Root CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	rootDER := issue(rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	rootCert, _ := x509.ParseCertificate(rootDER)

	interKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	interTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Test Intermediate CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	interDER := issue(interTmpl, rootCert, &interKey.PublicKey, rootKey)
	interCert, _ := x509.ParseCertificate(interDER)

	leafKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER := issue(leafTmpl, interCert, &leafKey.PublicKey, interKey)

	pkcs8, _ := x509.MarshalPKCS8PrivateKey(leafKey)
	enc := func(typ string, der []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}) }
	return testChain{
		leaf: enc("CERTIFICATE", leafDER), intermediate: enc("CERTIFICATE", interDER), root: enc("CERTIFICATE", rootDER),
		key: enc("PRIVATE KEY", pkcs8), rsaKey: enc("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(leafKey)),
	}
}

func joinPEM(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func certsIn(t *testing.T, data []byte) [][]byte {
	t.Helper()
	var out [][]byte
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return out
		}
		if block.Type != "CERTIFICATE" {
			t.Fatalf("unexpected %s block in the certificate file", block.Type)
		}
		out = append(out, block.Bytes)
	}
}

func derOf(t *testing.T, p []byte) []byte {
	block, _ := pem.Decode(p)
	return block.Bytes
}

func TestPrepareCustomCertificateAcceptsEveryCommonLayout(t *testing.T) {
	c := newTestChain(t, "shop.example.com")
	glued := bytes.ReplaceAll(joinPEM(c.leaf, c.intermediate), []byte("-----\n-----BEGIN"), []byte("----------BEGIN"))
	crlf := bytes.ReplaceAll(joinPEM(c.leaf, c.intermediate), []byte("\n"), []byte("\r\n"))
	bagAttributes := joinPEM([]byte("Bag Attributes\n    friendlyName: shop\nsubject=/CN=shop.example.com\n"), c.leaf, c.intermediate)

	cases := []struct {
		name     string
		cert     []byte
		key      []byte
		wantRoot bool
	}{
		{"leaf + intermediate (fullchain)", joinPEM(c.leaf, c.intermediate), c.key, false},
		{"full chain with root", joinPEM(c.leaf, c.intermediate, c.root), c.key, true},
		{"reversed order", joinPEM(c.root, c.intermediate, c.leaf), c.key, true},
		{"intermediate first", joinPEM(c.intermediate, c.leaf), c.key, false},
		{"one .pem with key, certs and root", joinPEM(c.key, c.leaf, c.intermediate, c.root), nil, true},
		{"key pasted into both fields", joinPEM(c.leaf, c.key, c.intermediate), c.key, false},
		{"RSA PRIVATE KEY", joinPEM(c.leaf, c.intermediate), c.rsaKey, false},
		{"blocks glued without newline", glued, c.key, false},
		{"CRLF line endings", crlf, bytes.ReplaceAll(c.key, []byte("\n"), []byte("\r\n")), false},
		{"openssl pkcs12 bag attributes", bagAttributes, c.key, false},
		{"separate CA bundle", joinPEM(c.leaf, []byte("\n"), c.intermediate, c.root), c.key, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := prepareCustomCertificate(tc.cert, tc.key)
			if err != nil {
				t.Fatalf("prepareCustomCertificate() error = %v", err)
			}
			certs := certsIn(t, got.CertificatePEM)
			if len(certs) != 2 || !bytes.Equal(certs[0], derOf(t, c.leaf)) || !bytes.Equal(certs[1], derOf(t, c.intermediate)) {
				t.Fatalf("chain = %d certs, want leaf then intermediate", len(certs))
			}
			if got.Intermediates != 1 || got.DroppedRoot != tc.wantRoot {
				t.Fatalf("intermediates = %d droppedRoot = %v", got.Intermediates, got.DroppedRoot)
			}
			if _, err := validateCertificateMaterial(got.CertificatePEM, got.PrivateKeyPEM, "shop.example.com", time.Now()); err != nil {
				t.Fatalf("prepared material does not validate: %v", err)
			}
			if bytes.Contains(got.CertificatePEM, []byte("PRIVATE KEY")) {
				t.Fatal("the private key leaked into the certificate file nginx serves")
			}
		})
	}
}

func TestPrepareCustomCertificateExplainsProblems(t *testing.T) {
	c := newTestChain(t, "shop.example.com")
	other := newTestChain(t, "shop.example.com")
	cases := []struct {
		name, want string
		cert, key  []byte
	}{
		{"no certificate", "no certificate found", c.key, nil},
		{"no key", "no private key found", joinPEM(c.leaf, c.intermediate), nil},
		{"key from another certificate", "matches the private key", joinPEM(c.leaf, c.intermediate), other.key},
		{"encrypted key", "password-protected", c.leaf, []byte("-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := prepareCustomCertificate(tc.cert, tc.key)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestInstallCustomWritesTheRebuiltChain(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-chain", "shop.example.com")
	c := newTestChain(t, "shop.example.com")
	svc := newTestService(t, db, &MockACMEClient{})

	cert, err := svc.InstallCustom(context.Background(), "ws-chain", "shop.example.com", joinPEM(c.key, c.root, c.intermediate, c.leaf), nil)
	if err != nil {
		t.Fatalf("InstallCustom() error = %v", err)
	}
	if cert.Status != "active" {
		t.Fatalf("status = %q error = %q", cert.Status, cert.ErrorMessage)
	}
}
