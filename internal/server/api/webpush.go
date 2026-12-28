package api

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

var pushEncoding = base64.RawURLEncoding

func (s *Server) notificationKey(owner, purpose string) []byte {
	mac := hmac.New(sha256.New, []byte(s.cfg.SecretKey))
	mac.Write([]byte("remote-notifications/" + purpose + "/" + owner))
	return mac.Sum(nil)
}
func (s *Server) vapid(owner string) *ecdsa.PrivateKey {
	for purpose := "vapid"; ; purpose += "." {
		key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), s.notificationKey(owner, purpose))
		if err == nil {
			return key
		}
	}
}
func publicKey(key *ecdsa.PrivateKey) string {
	pub, _ := key.PublicKey.Bytes()
	return pushEncoding.EncodeToString(pub)
}

type subscription struct {
	Endpoint string
	Keys     struct{ P256dh, Auth string }
}

func (sub subscription) decode() (*ecdh.PublicKey, []byte, error) {
	raw, err := pushEncoding.DecodeString(sub.Keys.P256dh)
	if err != nil {
		return nil, nil, err
	}
	auth, err := pushEncoding.DecodeString(sub.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return nil, nil, errors.New("invalid subscription")
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	return pub, auth, err
}

// RFC 8291, one final aes128gcm record.
func pushRequest(sub subscription, body []byte, key *ecdsa.PrivateKey, subject string) (*http.Request, error) {
	peer, auth, err := sub.decode()
	if err != nil {
		return nil, err
	}
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := ephemeral.ECDH(peer)
	if err != nil {
		return nil, err
	}
	pub := ephemeral.PublicKey().Bytes()
	salt := make([]byte, 16)
	rand.Read(salt)
	ikm, _ := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(peer.Bytes())+string(pub), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	header := append(salt, 0, 0, 16, 0, 65)
	payload := aead.Seal(append(header, pub...), nonce, append(body, 2), nil)
	req, err := http.NewRequest("POST", sub.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	claims, _ := json.Marshal(map[string]any{"aud": "https://" + req.URL.Host, "exp": time.Now().Unix() + 3600, "sub": subject})
	jwt := pushEncoding.EncodeToString([]byte("{\"typ\":\"JWT\",\"alg\":\"ES256\"}")) + "." + pushEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(jwt))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return nil, err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	req.Header.Set("Authorization", "vapid t="+jwt+"."+pushEncoding.EncodeToString(sig)+", k="+publicKey(key))
	req.Header.Set("TTL", "300")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	return req, nil
}
