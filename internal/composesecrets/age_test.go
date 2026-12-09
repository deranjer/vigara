package composesecrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeAgeEnvironmentRoundTripAndRecovery(t *testing.T) {
	dir := t.TempDir()
	recipients := []string{}
	files := []string{}
	for _, name := range []string{"editor", "agent", "recovery", "replacement"} {
		file := filepath.Join(dir, name+".agekey")
		key, err := EnsureAgeIdentity(file)
		if err != nil {
			t.Fatal(err)
		}
		again, err := EnsureAgeIdentity(file)
		if err != nil || key != again {
			t.Fatal("identity changed", err)
		}
		recipients = append(recipients, key)
		files = append(files, file)
	}
	plain := []byte("# Keep comments\nPASSWORD='import-secret'\nMULTILINE=\"first\nsecond\"\n")
	ciphertext, err := EncryptAgeDotenv(context.Background(), plain, recipients[:3])
	if err != nil {
		t.Fatal(err)
	}
	if !IsAgeArtifact(ciphertext) || strings.Contains(string(ciphertext), "import-secret") {
		t.Fatal("plaintext leaked")
	}
	for _, file := range files[:3] {
		got, err := DecryptDotenv(context.Background(), "not-installed", file, ciphertext)
		if err != nil || string(got) != string(plain) {
			t.Fatal("recipient cannot decrypt", err)
		}
	}
	rotated, err := RotateDotenv(context.Background(), "not-installed", files[0], ciphertext, []string{recipients[0], recipients[1], recipients[3]})
	if err != nil || !IsAgeArtifact(rotated) {
		t.Fatal("rotation changed format", err)
	}
	if _, err = DecryptDotenv(context.Background(), "", files[2], rotated); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("removed recipient should report a mismatch, got %v", err)
	}
	missing := filepath.Join(dir, "missing.agekey")
	if _, err = DecryptDotenv(context.Background(), "", missing, rotated); !errors.Is(err, ErrIdentityMissing) || strings.Contains(err.Error(), missing) {
		t.Fatalf("missing identity should produce a path-free error, got %v", err)
	}
	badKey := filepath.Join(dir, "invalid.agekey")
	if err = os.WriteFile(badKey, []byte("invalid identity"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = DecryptDotenv(context.Background(), "", badKey, rotated); !errors.Is(err, ErrIdentityUnusable) {
		t.Fatalf("invalid identity should be reported as unusable, got %v", err)
	}
	if _, err = DecryptDotenv(context.Background(), "", files[0], ciphertext[:len(ciphertext)/2]); !errors.Is(err, ErrInvalidArtifact) {
		t.Fatalf("truncated ciphertext should be reported as invalid, got %v", err)
	}
}

func TestImportIdentityRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err := EnsureAgeIdentity(filepath.Join(link, "key")); err == nil {
		t.Fatal("symlink ancestor accepted")
	}
}
