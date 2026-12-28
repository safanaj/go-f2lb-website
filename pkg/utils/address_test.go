package utils

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/blinklabs-io/gouroboros/ledger/common"
)

const (
	// a known mainnet stake address
	testStakeAddress = "stake1u8ms7ldpd7qkql8q6cagpusvhfpk3wmqzm9gauq8nt6q07qss896d"
	// the blake2b-224 stake key hash encoded in testStakeAddress
	testStakeKeyHash = "f70f7da16f81607ce0d63a80f20cba4368bb6016ca8ef0079af407f8"
)

func TestStakeAddressToStakeKeyHash(t *testing.T) {
	kh, err := StakeAddressToStakeKeyHash(testStakeAddress)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if kh != testStakeKeyHash {
		t.Errorf("got key hash %s, want %s", kh, testStakeKeyHash)
	}
}

func TestStakeKeyHashToStakeAddress(t *testing.T) {
	addr, err := StakeKeyHashToStakeAddress(testStakeKeyHash)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if addr != testStakeAddress {
		t.Errorf("got stake address %s, want %s", addr, testStakeAddress)
	}
	if !strings.HasPrefix(addr, "stake1") {
		t.Errorf("stake address %s does not have the expected stake1 prefix", addr)
	}
}

// round trip: stake address -> key hash hex -> stake address
func TestStakeAddressRoundTrip(t *testing.T) {
	kh, err := StakeAddressToStakeKeyHash(testStakeAddress)
	if err != nil {
		t.Fatalf("StakeAddressToStakeKeyHash failed: %v", err)
	}
	addr, err := StakeKeyHashToStakeAddress(kh)
	if err != nil {
		t.Fatalf("StakeKeyHashToStakeAddress failed: %v", err)
	}
	if addr != testStakeAddress {
		t.Errorf("round trip got %s, want %s", addr, testStakeAddress)
	}

	// the OrDie wrappers must behave the same on valid input
	if got := StakeAddressToStakeKeyHashOrDie(testStakeAddress); got != kh {
		t.Errorf("StakeAddressToStakeKeyHashOrDie got %s, want %s", got, kh)
	}
	if got := StakeKeyHashToStakeAddressOrDie(kh); got != addr {
		t.Errorf("StakeKeyHashToStakeAddressOrDie got %s, want %s", got, addr)
	}
}

// a base address (addr1...) must return its stake key hash
func TestStakeAddressToStakeKeyHashFromBaseAddress(t *testing.T) {
	payHash := common.NewBlake2b224([]byte("payment key hash"))
	stakeHash := common.NewBlake2b224([]byte("stake key hash"))
	baseAddr, err := common.NewAddressFromParts(
		common.AddressTypeKeyKey, common.AddressNetworkMainnet, payHash[:], stakeHash[:])
	if err != nil {
		t.Fatalf("failed to build base address: %v", err)
	}
	baseAddrStr := baseAddr.String()
	if !strings.HasPrefix(baseAddrStr, "addr1") {
		t.Fatalf("built address %s does not have the expected addr1 prefix", baseAddrStr)
	}

	kh, err := StakeAddressToStakeKeyHash(baseAddrStr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := hex.EncodeToString(stakeHash[:]); kh != want {
		t.Errorf("got stake key hash %s, want %s", kh, want)
	}
}

func TestStakeAddressToStakeKeyHashErrors(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{"invalid string", "not-an-address"},
		{"empty string", ""},
		{
			// an enterprise address has no staking part
			"unsupported address type",
			mustAddressFromParts(t, common.AddressTypeKeyNone,
				common.AddressNetworkMainnet, common.NewBlake2b224([]byte("payment key hash")).Bytes(), nil),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kh, err := StakeAddressToStakeKeyHash(tt.value)
			if err == nil {
				t.Errorf("expected an error for %q, got key hash %q", tt.value, kh)
			}
			if kh != "" {
				t.Errorf("expected empty key hash on error, got %q", kh)
			}
		})
	}
}

func TestStakeKeyHashToStakeAddressErrors(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{"invalid hex", "zz"},
		{"odd length hex", "f70"},
		{"empty string", ""},
		{"key hash too short", "abcd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, err := StakeKeyHashToStakeAddress(tt.value)
			if err == nil {
				t.Errorf("expected an error for %q, got stake address %q", tt.value, addr)
			}
			if addr != "" {
				t.Errorf("expected empty stake address on error, got %q", addr)
			}
		})
	}
}

func mustAddressFromParts(t *testing.T, addrType, networkId uint8, paymentAddr, stakingAddr []byte) string {
	t.Helper()
	addr, err := common.NewAddressFromParts(addrType, networkId, paymentAddr, stakingAddr)
	if err != nil {
		t.Fatalf("failed to build address: %v", err)
	}
	return addr.String()
}
