package applemusic

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func TestDeveloperToken(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key) // .p8 files are PKCS#8
	p8 := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	ts, err := NewTokenSource("TEAMID1234", "KEYID12345", p8)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ts.Token()
	if err != nil {
		t.Fatal(err)
	}
	tok, err := jwt.Parse(s, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
		jwt.WithValidMethods([]string{"ES256"}), jwt.WithIssuer("TEAMID1234"))
	if err != nil {
		t.Fatal(err)
	}
	if tok.Header["kid"] != "KEYID12345" {
		t.Fatalf("kid = %v", tok.Header["kid"])
	}
	if again, _ := ts.Token(); again != s {
		t.Fatal("expected cached token")
	}
}
