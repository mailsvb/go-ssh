package ui

import (
	"testing"

	"go-ssh/internal/sshclient"
)

func TestCryptoFormValues(t *testing.T) {
	var f cryptoForm
	f.show(nil)
	v, msg := cryptoToStore(f.values())
	if msg != "" || v != nil {
		t.Fatalf("defaults should store nil, got %+v %q", v, msg)
	}

	f.set(sshclient.Modern())
	v, msg = cryptoToStore(f.values())
	if msg != "" || v == nil || !sshclient.SameSet(v, sshclient.Modern()) {
		t.Fatalf("modern: %+v %q", v, msg)
	}

	for _, b := range f.checks[sshclient.Cipher] {
		b.Value = false
	}
	if _, msg := cryptoToStore(f.values()); msg != "Allow at least one cipher." {
		t.Errorf("empty ciphers: %q", msg)
	}

	// Every legacy algorithm is listed, tagged, whether allowed or not.
	s := sshclient.Defaults()
	s.Ciphers = append(s.Ciphers, "aes128-cbc")
	f.show(s)
	items := map[string]msItem{}
	for _, it := range f.items(sshclient.Cipher) {
		items[it.name] = it
	}
	if len(items) != len(sshclient.Catalog(sshclient.Cipher)) {
		t.Errorf("dropdown lists %d of %d ciphers", len(items), len(sshclient.Catalog(sshclient.Cipher)))
	}
	for name, on := range map[string]bool{"aes128-cbc": true, "3des-cbc": false} {
		it, ok := items[name]
		if !ok || !it.danger || it.tag != "legacy, insecure" || it.value.Value != on {
			t.Errorf("%s: listed=%v item=%+v, want ticked=%v and tagged legacy", name, ok, it, on)
		}
	}
	if it := items["aes256-gcm@openssh.com"]; it.danger || it.tag != "AEAD" {
		t.Errorf("aes256-gcm item: %+v", it)
	}
}
