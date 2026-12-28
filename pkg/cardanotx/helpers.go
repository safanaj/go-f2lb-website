package cardanotx

import (
	"errors"
	"math/big"
	"strings"

	"github.com/blinklabs-io/gouroboros/ledger/common"
)

// bigInt is a small checked uint64 helper.
type bigInt struct{ v *big.Int }

func (b *bigInt) SetU(u uint64) *bigInt { b.v = new(big.Int).SetUint64(u); return b }
func (b *bigInt) addU(u uint64) *bigInt { b.v.Add(b.v, new(big.Int).SetUint64(u)); return b }
func (b *bigInt) overflows() bool       { return !b.v.IsUint64() }
func (b *bigInt) u64() uint64           { return b.v.Uint64() }

// StakeKeyHashFromStakeAddress returns the stake credential key hash of a
// bech32 stake address (stake1... / stake_test1...). Script based stake
// addresses are rejected: the delegation certificate built here always
// carries a key hash credential.
func StakeKeyHashFromStakeAddress(stakeAddr string) ([28]byte, error) {
	var out [28]byte
	if !strings.HasPrefix(stakeAddr, "stake1") && !strings.HasPrefix(stakeAddr, "stake_test1") {
		return out, errors.New("not a bech32 stake address (stake1.../stake_test1...): " + stakeAddr)
	}
	addr, err := common.NewAddress(stakeAddr)
	if err != nil {
		return out, err
	}
	if addr.Type() == common.AddressTypeNoneScript {
		return out, errors.New("script stake addresses are not supported: " + stakeAddr)
	}
	if addr.Type() != common.AddressTypeNoneKey {
		return out, errors.New("not a stake address: " + stakeAddr)
	}
	return addr.StakeKeyHash(), nil
}

// PoolKeyHashFromPoolID returns the 28 byte pool key hash of a bech32 pool
// id (pool1...).
func PoolKeyHashFromPoolID(poolID string) ([28]byte, error) {
	var out [28]byte
	if !strings.HasPrefix(poolID, "pool1") {
		return out, errors.New("not a bech32 pool id (pool1...): " + poolID)
	}
	p, err := common.NewPoolIdFromBech32(poolID)
	if err != nil {
		return out, err
	}
	return p, nil
}

// StakeAddressFromKeyHash returns the bech32 stake address of a stake key
// hash on the given network (common.AddressNetworkMainnet / Testnet).
func StakeAddressFromKeyHash(keyHash [28]byte, network uint8) (string, error) {
	addr, err := common.NewAddressFromParts(common.AddressTypeNoneKey, network, nil, keyHash[:])
	if err != nil {
		return "", err
	}
	return addr.String(), nil
}

// AddressFromKeyHashes returns the bech32 base address (payment key hash,
// stake key hash) on the given network.
func AddressFromKeyHashes(paymentKeyHash, stakeKeyHash [28]byte, network uint8) (string, error) {
	addr, err := common.NewAddressFromParts(common.AddressTypeKeyKey, network, paymentKeyHash[:], stakeKeyHash[:])
	if err != nil {
		return "", err
	}
	return addr.String(), nil
}
