package tls

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"testing"
)

func TestCheckKeyType(t *testing.T) {
	for _, ok := range []string{"", KeyTypeEC256, KeyTypeEC384, KeyTypeEC521, KeyTypeRSA2048, KeyTypeRSA4096} {
		if err := CheckKeyType(ok); err != nil {
			t.Errorf("CheckKeyType(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"rsa1024", "EC256", "ed25519", "2048"} {
		if err := CheckKeyType(bad); err == nil {
			t.Errorf("CheckKeyType(%q) accepted a type the panel does not offer", bad)
		}
	}
}

// generateKey decides what an order actually gets, so each offered value must
// produce a key of that algorithm and size, and an unknown value must fall back
// to the default rather than fail: a hand-edited setting must not stop a
// renewal from going out. The key must also name itself back correctly, since
// that is what the certificate row records.
func TestGenerateKeyMakesTheAskedKey(t *testing.T) {
	for _, c := range []struct {
		keyType string
		want    string
	}{
		{KeyTypeEC256, KeyTypeEC256},
		{KeyTypeEC384, KeyTypeEC384},
		{KeyTypeEC521, KeyTypeEC521},
		{KeyTypeRSA2048, KeyTypeRSA2048},
		{KeyTypeRSA4096, KeyTypeRSA4096},
		{"nonsense", DefaultKeyType},
	} {
		t.Run(c.keyType, func(t *testing.T) {
			signer, err := generateKey(c.keyType)
			if err != nil {
				t.Fatalf("generate: %v", err)
			}
			if got := keyTypeOf(signer.Public()); got != c.want {
				t.Fatalf("generated %T, which keyTypeOf calls %q, want %q", signer, got, c.want)
			}
		})
	}
}

// The row records the key that is on disk, so keyTypeOf must name the real
// algorithm and size, not the requested one.
func TestKeyTypeOfNamesTheRealKey(t *testing.T) {
	ec256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ec384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	ec521, _ := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	rsa2048, _ := rsa.GenerateKey(rand.Reader, 2048)
	rsa4096, _ := rsa.GenerateKey(rand.Reader, 4096)

	for want, pub := range map[string]crypto.PublicKey{
		KeyTypeEC256:   ec256.Public(),
		KeyTypeEC384:   ec384.Public(),
		KeyTypeEC521:   ec521.Public(),
		KeyTypeRSA2048: rsa2048.Public(),
		KeyTypeRSA4096: rsa4096.Public(),
	} {
		if got := keyTypeOf(pub); got != want {
			t.Errorf("keyTypeOf(%T) = %q, want %q", pub, got, want)
		}
	}
}
