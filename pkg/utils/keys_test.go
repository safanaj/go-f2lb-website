package utils

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"testing"

	"github.com/btcsuite/btcd/btcutil/bech32"
	"golang.org/x/crypto/blake2b"
)

func TestStakePublicKeyPrefixes(t *testing.T) {
	if StakePublicKeyPrefix != "stake_vk" {
		t.Errorf("StakePublicKeyPrefix = %q, want %q", StakePublicKeyPrefix, "stake_vk")
	}
	if StakeExtendedPublicKeyPrefix != "stake_xvk" {
		t.Errorf("StakeExtendedPublicKeyPrefix = %q, want %q", StakeExtendedPublicKeyPrefix, "stake_xvk")
	}
}

func TestPubKeyFromBech32RoundTrip(t *testing.T) {
	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	bech, err := bech32.EncodeFromBase256(StakePublicKeyPrefix, pubKey)
	if err != nil {
		t.Fatal(err)
	}

	got, err := PubKeyFromBech32(bech)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, pubKey) {
		t.Errorf("PubKeyFromBech32 round trip failed: got %x, want %x", got, pubKey)
	}
}

func TestPubKeyHash(t *testing.T) {
	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	got, err := PubKeyHash(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	// compute the blake2b-224 directly
	h, err := blake2b.New(224/8, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Write(pubKey)
	want := h.Sum(nil)
	if !bytes.Equal(got, want) {
		t.Errorf("PubKeyHash = %s, want %s (blake2b-224 of the key)",
			hex.EncodeToString(got), hex.EncodeToString(want[:]))
	}
	if len(got) != 224/8 {
		t.Errorf("PubKeyHash len = %d, want %d", len(got), 224/8)
	}
}

func TestXPubKeyFromBech32(t *testing.T) {
	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// an extended public key is the 32 bytes public key plus the 32 bytes chain code
	xpubKey := make([]byte, XPubKeySize)
	copy(xpubKey, pubKey)
	copy(xpubKey[ed25519.PublicKeySize:], []byte("0123456789abcdef0123456789abcdef"))

	bech, err := bech32.EncodeFromBase256(StakeExtendedPublicKeyPrefix, xpubKey)
	if err != nil {
		t.Fatal(err)
	}

	got, chainCode, err := XPubKeyFromBech32(bech)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, xpubKey[:ed25519.PublicKeySize]) {
		t.Errorf("XPubKeyFromBech32 key = %x, want %x (the first 32 bytes)",
			got, xpubKey[:ed25519.PublicKeySize])
	}
	if !bytes.Equal(chainCode[:], xpubKey[ed25519.PublicKeySize:]) {
		t.Errorf("XPubKeyFromBech32 chain code = %x, want %x (the last 32 bytes)",
			chainCode, xpubKey[ed25519.PublicKeySize:])
	}
}

func TestPubKeyFromBech32Errors(t *testing.T) {
	if _, err := PubKeyFromBech32("stake_vk1invalidchecksum"); err == nil {
		t.Error("PubKeyFromBech32 on a string with invalid checksum should fail")
	}
	// a valid bech32 string but with an empty data part
	if _, _, err := XPubKeyFromBech32("stake_xvk1qqqqq"); err == nil {
		t.Error("XPubKeyFromBech32 on a key shorter than 32 bytes should fail")
	}
}
