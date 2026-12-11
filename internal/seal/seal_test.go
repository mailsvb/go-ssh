package seal

import (
	"bytes"
	"errors"
	"testing"
)

const testMagic = "TESTMAGIC1"

func TestRoundTrip(t *testing.T) {
	plain := []byte("connections: []\n")
	sealed, err := Seal(testMagic, plain, "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, plain) {
		t.Fatal("plaintext visible in the envelope")
	}
	got, salt, err := Open(testMagic, sealed, "secret")
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
	headLen := HeadLen(testMagic)
	// the salt is kept across writes, the nonce is not
	again, err := Seal(testMagic, plain, "secret", salt)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again[:headLen-24], sealed[:headLen-24]) || bytes.Equal(again, sealed) {
		t.Fatal("reseal should keep the salt and change the nonce")
	}
	if _, _, err := Open(testMagic, sealed, "wrong"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong password: %v", err)
	}
	for _, i := range []int{0, len(testMagic) + 5, headLen + 1, len(sealed) - 1} {
		bad := bytes.Clone(sealed)
		bad[i] ^= 1
		if _, _, err := Open(testMagic, bad, "secret"); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("flipped byte %d: %v", i, err)
		}
	}
	if _, _, err := Open(testMagic, []byte("hello"), "secret"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestMagicMismatch(t *testing.T) {
	sealed, err := Seal("AAAAAAAAA1", []byte("x"), "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Open("BBBBBBBBB1", sealed, "secret"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("other magic: %v", err)
	}
	// same length magic patched in: the header is authenticated
	bad := append([]byte("BBBBBBBBB1"), sealed[10:]...)
	if _, _, err := Open("BBBBBBBBB1", bad, "secret"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("patched magic: %v", err)
	}
}

func TestEmptyPassword(t *testing.T) {
	if _, err := Seal(testMagic, []byte("x"), "", nil); err == nil {
		t.Fatal("empty password accepted")
	}
}
