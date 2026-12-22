package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const pairAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

func NewID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func RandomToken(prefix string) (plain, hash string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	plain = prefix + hex.EncodeToString(b)
	return plain, HashToken(plain), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func GeneratePairingCode() (code, hash string, err error) {
	var b strings.Builder
	max := big.NewInt(int64(len(pairAlphabet)))
	for i := 0; i < 6; i++ {
		n, e := rand.Int(rand.Reader, max)
		if e != nil {
			return "", "", e
		}
		b.WriteByte(pairAlphabet[n.Int64()])
	}
	code = b.String()
	return code, HashToken(strings.ToUpper(code)), nil
}

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// SignApprovalToken creates an HMAC-SHA256 approval token binding callID,
// deviceID, argsHash, and expiration timestamp.
func SignApprovalToken(secret, callID, deviceID, argsHash string, expUnix int64) string {
	msg := fmt.Sprintf("%s|%s|%s|%d", callID, deviceID, argsHash, expUnix)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	return fmt.Sprintf("%d.%s", expUnix, hex.EncodeToString(mac.Sum(nil)))
}

func VerifyApprovalToken(secret, token, callID, deviceID, argsHash string, nowUnix int64) bool {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return false
	}
	var expUnix int64
	if _, err := fmt.Sscanf(parts[0], "%d", &expUnix); err != nil || expUnix < nowUnix {
		return false
	}
	expected := SignApprovalToken(secret, callID, deviceID, argsHash, expUnix)
	return hmac.Equal([]byte(token), []byte(expected))
}

// GenerateTOTPSecret returns a Base32-encoded 160-bit RFC 6238 secret.
func GenerateTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

func TOTPUri(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// VerifyTOTP checks a 6-digit RFC 6238 code with +-1 time step clock skew tolerance.
func VerifyTOTP(secret, code string, now time.Time) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(clean)
	if err != nil {
		return false
	}
	counter := now.Unix() / 30
	for delta := int64(-1); delta <= 1; delta++ {
		if hotpCode(key, uint64(counter+delta)) == code {
			return true
		}
	}
	return false
}

func hotpCode(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	bin := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", bin%1_000_000)
}

// EncryptSecret encrypts a plaintext API key using AES-256-GCM derived from secretKey.
func EncryptSecret(secretKey, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	key := sha256.Sum256([]byte(secretKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return hex.EncodeToString(ct), nil
}

// DecryptSecret decrypts an AES-256-GCM hex payload created by EncryptSecret.
func DecryptSecret(secretKey, enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	raw, err := hex.DecodeString(enc)
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(secretKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return "", errors.New("ciphertext too short")
	}
	pt, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// MaskSecret returns a redacted preview suitable for UI display.
func MaskSecret(plain string) string {
	if plain == "" {
		return ""
	}
	if len(plain) <= 6 {
		return "****"
	}
	return plain[:3] + "****" + plain[len(plain)-4:]
}

// SignPairDownload signs a short-lived pre-configured agentd download URL.
func SignPairDownload(secret, code, deviceName, rootsCSV string, expMS int64) string {
	msg := fmt.Sprintf("pairdl|%s|%s|%s|%d", strings.ToUpper(code), deviceName, rootsCSV, expMS)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifyPairDownload(secret, sig, code, deviceName, rootsCSV string, expMS, nowMS int64) bool {
	if expMS <= nowMS {
		return false
	}
	expected := SignPairDownload(secret, code, deviceName, rootsCSV, expMS)
	return hmac.Equal([]byte(sig), []byte(expected))
}
