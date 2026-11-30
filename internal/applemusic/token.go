package applemusic

import (
	"crypto/ecdsa"
	"fmt"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TokenSource mints Apple Music developer tokens: ES256 JWTs signed with a
// MusicKit private key, with kid=<Key ID> and iss=<Team ID>. Apple caps
// expiry at 15777000s (~6 months); we mint short-lived tokens and cache them.
type TokenSource struct {
	teamID, keyID string
	key           *ecdsa.PrivateKey
	ttl           time.Duration
	now           func() time.Time

	mu     sync.Mutex
	token  string
	expiry time.Time
}

func NewTokenSource(teamID, keyID, privateKeyPEM string) (*TokenSource, error) {
	key, err := jwt.ParseECPrivateKeyFromPEM([]byte(privateKeyPEM))
	if err != nil {
		return nil, fmt.Errorf("parse MusicKit .p8 key: %w", err)
	}
	return &TokenSource{teamID: teamID, keyID: keyID, key: key, ttl: 12 * time.Hour, now: time.Now}, nil
}

func (ts *TokenSource) Token() (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	now := ts.now()
	if ts.token != "" && now.Before(ts.expiry.Add(-5*time.Minute)) {
		return ts.token, nil
	}
	exp := now.Add(ts.ttl)
	t := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"iss": ts.teamID,
		"iat": now.Unix(),
		"exp": exp.Unix(),
	})
	t.Header["kid"] = ts.keyID
	signed, err := t.SignedString(ts.key)
	if err != nil {
		return "", fmt.Errorf("sign developer token: %w", err)
	}
	ts.token, ts.expiry = signed, exp
	return signed, nil
}
