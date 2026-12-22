package auth

import (
	"testing"
	"time"
)

func TestPasswordAndTokens(t *testing.T) {
	hash, err := HashPassword("s3cr3t-password!")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(hash, "s3cr3t-password!") {
		t.Fatal("expected password match")
	}
	if CheckPassword(hash, "wrong") {
		t.Fatal("expected mismatch")
	}

	tok := SignApprovalToken("secret-key", "c1", "d1", "h1", 2000)
	if !VerifyApprovalToken("secret-key", tok, "c1", "d1", "h1", 1500) {
		t.Fatal("expected valid approval token")
	}
	if VerifyApprovalToken("secret-key", tok, "c1", "d1", "tampered", 1500) {
		t.Fatal("expected tampered hash rejected")
	}
	if VerifyApprovalToken("secret-key", tok, "c1", "d1", "h1", 2500) {
		t.Fatal("expected expired token rejected")
	}
}

func TestTOTP(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	uri := TOTPUri("RemoteAgent", "alice", secret)
	if uri == "" {
		t.Fatal("empty uri")
	}
	if VerifyTOTP(secret, "000000", now) && VerifyTOTP(secret, "999999", now) {
		t.Fatal("unexpected totp match")
	}
}

func TestPairingCodeFormat(t *testing.T) {
	code, hash, err := GeneratePairingCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 6 || len(hash) != 64 {
		t.Fatalf("unexpected pairing code len=%d hash=%d", len(code), len(hash))
	}
}

func TestSecretEncryptionAndPairDownloadSig(t *testing.T) {
	enc, err := EncryptSecret("master-secret-key", "sk-my-secret-api-key-1234")
	if err != nil {
		t.Fatal(err)
	}
	if enc == "sk-my-secret-api-key-1234" {
		t.Fatal("secret was not encrypted")
	}
	plain, err := DecryptSecret("master-secret-key", enc)
	if err != nil || plain != "sk-my-secret-api-key-1234" {
		t.Fatalf("decrypt mismatch: %q err=%v", plain, err)
	}
	if MaskSecret(plain) != "sk-****1234" {
		t.Fatalf("unexpected mask: %q", MaskSecret(plain))
	}

	sig := SignPairDownload("k", "FLAPC4", "PC", "*", 5000)
	if !VerifyPairDownload("k", sig, "FLAPC4", "PC", "*", 5000, 1000) {
		t.Fatal("expected valid pair download sig")
	}
	if VerifyPairDownload("k", sig, "FLAPC4", "PC", "C:\\", 5000, 1000) {
		t.Fatal("expected tampered roots rejected")
	}
	if VerifyPairDownload("k", sig, "FLAPC4", "PC", "*", 5000, 6000) {
		t.Fatal("expected expired sig rejected")
	}
}
