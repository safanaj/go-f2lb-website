package cose

import (
	cryptolib "crypto"
	"crypto/ed25519"
	"crypto/sha512"
	"io"
	"strconv"

	"filippo.io/edwards25519"
)

// prvKey is an ed25519 extended private key: the 32 bytes of key material
// (the seed) followed by the 32 bytes of chain code. It provides both the
// standard ed25519 signing (ignoring the chain code) and the extended
// ed25519 (ed25519e) signing used by the Cardano extended keys.
//
// This is copied from github.com/safanaj/cardano-go v0.1.23
// crypto/key.go (GPL-3.0, same project author), reduced to the subset
// needed by this package.
type prvKey []byte

func (sk prvKey) Seed() []byte {
	return sk[:32]
}

// PrivateKey returns the standard ed25519 private key derived from the
// seed (the first 32 bytes), the chain code is ignored.
func (sk prvKey) PrivateKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(sk.Seed())
}

// pubKeyBytes returns the public key of the extended private key. For the
// extended ed25519 scheme the public key is derived clamping the key
// material (the seed), and not hashing it.
func (sk prvKey) pubKeyBytes() []byte {
	// this is used for derivation, we are not hashing the seed
	s, _ := edwards25519.NewScalar().SetBytesWithClamping(sk.Seed())
	return (&edwards25519.Point{}).ScalarBaseMult(s).Bytes()
}

// SignExtended signs the message with the extended ed25519 scheme
// (ed25519e) as used by the Cardano extended keys, where the second half
// of the private key is used as the prefix to compute the nonce.
func (sk prvKey) SignExtended(message []byte) []byte {
	if l := len(sk); l != ed25519.PrivateKeySize {
		panic("ed25519: bad private key length: " + strconv.Itoa(l))
	}
	sig := make([]byte, ed25519.SignatureSize)

	h := sha512.New()
	var messageDigest, hramDigest [64]byte
	var expandedSecretKey [32]byte
	copy(expandedSecretKey[:], sk[:32])
	x, err := edwards25519.NewScalar().SetBytesWithClamping(expandedSecretKey[:])
	if err != nil {
		panic(err)
	}

	h.Write(sk[32:])
	h.Write(message)
	h.Sum(messageDigest[:0])

	m, err := edwards25519.NewScalar().SetUniformBytes(messageDigest[:])
	if err != nil {
		panic("ed25519: internal error: setting scalar failed")
	}

	encodedR := (&edwards25519.Point{}).ScalarBaseMult(m).Bytes()

	h.Reset()
	h.Write(encodedR[:])
	h.Write(sk.pubKeyBytes())
	h.Write(message)
	h.Sum(hramDigest[:0])

	r, err := edwards25519.NewScalar().SetUniformBytes(hramDigest[:])
	if err != nil {
		panic("ed25519: internal error: setting scalar failed")
	}

	s := edwards25519.NewScalar().MultiplyAdd(r, x, m).Bytes()

	copy(sig[:], encodedR[:])
	copy(sig[32:], s[:])

	return sig
}

// extendedEd25519Signer adapts a prvKey to the cryptolib.Signer interface,
// signing with the extended ed25519 scheme.
type extendedEd25519Signer prvKey

func (sk prvKey) ExtendedEd25519Signer() cryptolib.Signer {
	return extendedEd25519Signer(sk)
}

func (e extendedEd25519Signer) Public() cryptolib.PublicKey {
	return ed25519.PublicKey(prvKey(e).pubKeyBytes())
}

func (e extendedEd25519Signer) Sign(rand io.Reader, digest []byte, opts cryptolib.SignerOpts) (signature []byte, err error) {
	return prvKey(e).SignExtended(digest), nil
}
