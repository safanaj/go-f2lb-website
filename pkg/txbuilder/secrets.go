package txbuilder

import (
	"encoding/json"
	"errors"
	"io"
	"os"

	"crypto/ed25519"

	"filippo.io/age"
	"filippo.io/age/armor"

	"github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/safanaj/go-f2lb/pkg/cardanotx"
)

// Errors returned by loadSecrets / NewPayer.
var (
	ErrSecretsFilePathIsDir         = errors.New("Secrets file path is directory")
	ErrSecretsFilePathIsNotReadable = errors.New("Secrets file path is not readable")
	ErrSecretsFileWrongContent      = errors.New("Secrets file content is invalid")
	ErrCalledTwice                  = errors.New("PGP prompt function called twice")
	ErrNonSymmetric                 = errors.New("Age non symmetric encryption")
	ErrEmptyPassphrase              = errors.New("Age empty passphrase")
)

// Secrets are the decrypted credentials of the payer.
type Secrets struct {
	// XPrvKey is the raw 96 byte extended private key (addr_xsk): 64 bytes
	// ed25519 private key followed by the chain code.
	XPrvKey []byte
	// StakeKeyHash is the 28 byte stake key hash (stake_vkh).
	StakeKeyHash [28]byte
	// Address is the mainnet base address of the payer: payment part =
	// hash of the public key of XPrvKey, stake part = StakeKeyHash.
	Address string
}

// xPrvKeyPublicKey returns the ed25519 public key of a 96 byte extended
// private key (or of a plain 64 byte private key).
func xPrvKeyPublicKey(xprv []byte) ed25519.PublicKey {
	return ed25519.NewKeyFromSeed(xprv[:ed25519.SeedSize]).Public().(ed25519.PublicKey)
}

// loadSecrets decrypts and parses the age (scrypt passphrase) encrypted
// JSON secrets file, with the keys "addr_xsk" (bech32 extended private
// key) and "stake_vkh" (bech32 stake key hash), and derives from them the
// payer address.
func loadSecrets() (*Secrets, error) {
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	secFile, err := os.Open(secretsFilePath)
	if err != nil {
		return nil, err
	}
	defer secFile.Close()

	identity, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, err
	}
	reader, err := age.Decrypt(armor.NewReader(secFile), identity)
	if err != nil {
		return nil, err
	}
	msgBytes, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}

	var secData map[string]string
	if err := json.Unmarshal(msgBytes, &secData); err != nil {
		return nil, err
	}
	xsk, ok := secData["addr_xsk"]
	if !ok {
		return nil, ErrSecretsFileWrongContent
	}
	svkh, ok := secData["stake_vkh"]
	if !ok {
		return nil, ErrSecretsFileWrongContent
	}

	s := &Secrets{}
	if s.XPrvKey, err = payerKeyFromBech32(xsk); err != nil {
		return nil, err
	}
	if s.StakeKeyHash, err = stakeKeyHashFromBech32(svkh); err != nil {
		return nil, err
	}
	pkh := common.Blake2b224Hash(xPrvKeyPublicKey(s.XPrvKey))
	if s.Address, err = cardanotx.AddressFromKeyHashes(pkh, s.StakeKeyHash, common.AddressNetworkMainnet); err != nil {
		return nil, err
	}
	return s, nil
}
