//go:build linux && integration

package tls

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-acme/lego/v4/certcrypto"
)

// A real order through Pebble at each key type the panel offers. The point is
// that the certificate the CA returns and the key written beside it really carry
// the requested key, not that the issuer passes the right string to lego.
func TestPebbleOrdersEveryKeyType(t *testing.T) {
	r := newRig(t)
	i := pebbleIssuer(t, r, nil)
	serveWebroot(t, i)

	for _, c := range []struct {
		keyType string
		verify  func(t *testing.T, pub any)
	}{
		{KeyTypeEC256, func(t *testing.T, pub any) {
			k, ok := pub.(*ecdsa.PublicKey)
			if !ok || k.Curve != elliptic.P256() {
				t.Fatalf("issued %T, want ECDSA P-256", pub)
			}
		}},
		{KeyTypeEC384, func(t *testing.T, pub any) {
			k, ok := pub.(*ecdsa.PublicKey)
			if !ok || k.Curve != elliptic.P384() {
				t.Fatalf("issued %T, want ECDSA P-384", pub)
			}
		}},
		{KeyTypeEC521, func(t *testing.T, pub any) {
			k, ok := pub.(*ecdsa.PublicKey)
			if !ok || k.Curve != elliptic.P521() {
				t.Fatalf("issued %T, want ECDSA P-521", pub)
			}
		}},
		{KeyTypeRSA2048, func(t *testing.T, pub any) {
			k, ok := pub.(*rsa.PublicKey)
			if !ok || k.N.BitLen() != 2048 {
				t.Fatalf("issued %T, want RSA 2048", pub)
			}
		}},
		{KeyTypeRSA4096, func(t *testing.T, pub any) {
			k, ok := pub.(*rsa.PublicKey)
			if !ok || k.N.BitLen() != 4096 {
				t.Fatalf("issued %T, want RSA 4096", pub)
			}
		}},
	} {
		t.Run(c.keyType, func(t *testing.T) {
			name := "kt-" + c.keyType + ".example.com"
			res, err := i.IssueHTTP01(context.Background(), name, []string{name}, c.keyType, "ops@example.com")
			if err != nil {
				t.Fatalf("IssueHTTP01(%s): %v", c.keyType, err)
			}
			if res.KeyType != c.keyType || res.KeyTypeOverride != c.keyType {
				t.Fatalf("result key type = %q, override = %q; want %q for both", res.KeyType, res.KeyTypeOverride, c.keyType)
			}

			// The pair on disk must load, and both halves must be the asked key.
			certFile, keyFile := SitePaths(i.root, name)
			certPEM, err := os.ReadFile(filepath.FromSlash(certFile))
			if err != nil {
				t.Fatal(err)
			}
			keyPEM, err := os.ReadFile(filepath.FromSlash(keyFile))
			if err != nil {
				t.Fatal(err)
			}
			pair, err := tls.X509KeyPair(certPEM, keyPEM)
			if err != nil {
				t.Fatalf("written files are not a matching pair: %v", err)
			}
			c.verify(t, pair.PrivateKey.(crypto.Signer).Public())

			leaf, err := certcrypto.ParsePEMCertificate(certPEM)
			if err != nil {
				t.Fatal(err)
			}
			c.verify(t, leaf.PublicKey)

			row, err := i.st.GetCert(context.Background(), name)
			if err != nil {
				t.Fatal(err)
			}
			if row.KeyType != c.keyType || row.KeyTypeOverride != c.keyType {
				t.Fatalf("stored row key type = %q, override = %q", row.KeyType, row.KeyTypeOverride)
			}
		})
	}
}
