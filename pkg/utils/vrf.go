package utils

import (
	"errors"
	"fmt"

	"github.com/blinklabs-io/gouroboros/ledger"
)

// sizes of the ECVRF-ED25519-SHA512-Elligator2 (ietf draft 03) vrf used by cardano
const (
	VrfPublicKeyBytes = 32
	VrfProofBytes     = 80
	VrfOutputBytes    = 64
)

var (
	ErrInvalidVrfPublicKey = errors.New("invalid vrf public key")
	ErrInvalidVrfProof     = errors.New("invalid proof")
	ErrVrfVerifyFailed     = errors.New("vrf verification failed")
)

// VrfVerify checks that proof is a valid vrf proof of msg made by the owner of pk,
// returning the vrf output (the proof hash) on success.
// The pk must be the 32 bytes ed25519 vrf public key, the proof the 80 bytes
// ietfdraft03 encoded proof as the one produced by cncli with libsodium.
func VrfVerify(pk, proof, msg []byte) ([]byte, error) {
	if len(pk) != VrfPublicKeyBytes {
		return nil, ErrInvalidVrfPublicKey
	}
	if len(proof) != VrfProofBytes {
		return nil, ErrInvalidVrfProof
	}

	out, err := ledger.VrfVerifyAndHash(pk, proof, msg)
	if err != nil {
		// do not propagate the underlying error, it can carry details about the key or the proof
		return nil, fmt.Errorf("%w: %v", ErrVrfVerifyFailed, err)
	}
	if len(out) != VrfOutputBytes {
		return nil, fmt.Errorf("%w: unexpected output length %d", ErrVrfVerifyFailed, len(out))
	}
	return out, nil
}
