package utils

import (
	"crypto/ed25519"
	"fmt"

	"github.com/btcsuite/btcd/btcutil/bech32"
	"golang.org/x/crypto/blake2b"
)

// Bech32 prefixes of the stake keys as specified in CIP-5
// (https://github.com/cardano-foundation/CIPs/tree/master/CIP5),
// as the ones used by the cardano-cli and the wallets.
const (
	StakePublicKeyPrefix         = "stake_vk"
	StakeExtendedPublicKeyPrefix = "stake_xvk"
)

// XPubKeySize is the size of an extended public key: the 32 bytes of the
// ed25519 public key followed by the 32 bytes of the chain code.
const XPubKeySize = ed25519.PublicKeySize + 32

// PubKeyFromBech32 decodes a bech32 encoded public key (for example one
// with the stake_vk prefix) into an ed25519 public key. No check is done
// on the decoded key length, as the original cardano-go crypto.NewPubKey
// used by the api handlers did.
func PubKeyFromBech32(bech string) (ed25519.PublicKey, error) {
	data, err := decodeBech32ToBase256(bech)
	if err != nil {
		return nil, err
	}
	return ed25519.PublicKey(data), nil
}

// XPubKeyFromBech32 decodes a bech32 encoded extended public key (for
// example one with the stake_xvk prefix), returning the ed25519 public key
// (the first 32 bytes of the decoded data) and the chain code (the
// following 32 bytes). The chain code is ignored by the api handlers.
func XPubKeyFromBech32(bech string) (ed25519.PublicKey, [ed25519.PublicKeySize]byte, error) {
	data, err := decodeBech32ToBase256(bech)
	if err != nil {
		return nil, [ed25519.PublicKeySize]byte{}, err
	}
	if len(data) < ed25519.PublicKeySize {
		return nil, [ed25519.PublicKeySize]byte{}, fmt.Errorf(
			"extended public key is too short: %d, expected at least %d",
			len(data), ed25519.PublicKeySize)
	}
	var chainCode [ed25519.PublicKeySize]byte
	if len(data) >= XPubKeySize {
		copy(chainCode[:], data[ed25519.PublicKeySize:XPubKeySize])
	}
	return ed25519.PublicKey(data[:ed25519.PublicKeySize]), chainCode, nil
}

// PubKeyHash returns the blake2b-224 hash of the given public key, as used
// for the cardano stake key hash.
func PubKeyHash(pk ed25519.PublicKey) ([]byte, error) {
	hash, err := blake2b.New(224/8, nil)
	if err != nil {
		return nil, err
	}
	if _, err := hash.Write(pk); err != nil {
		return nil, err
	}
	return hash.Sum(nil), nil
}

// decodeBech32ToBase256 decodes a bech32 string to its base256 encoded data,
// the hrp is dropped, as the original cardano-go bech32.DecodeToBase256 did.
// The bech32 length is not limited, as needed for the key prefixes because
// an encoded 64 bytes extended key exceeds the bech32 90 characters limit.
func decodeBech32ToBase256(bech string) ([]byte, error) {
	_, data, err := bech32.DecodeNoLimit(bech)
	if err != nil {
		return nil, err
	}
	converted, err := bech32.ConvertBits(data, 5, 8, false)
	if err != nil {
		return nil, err
	}
	return converted, nil
}
