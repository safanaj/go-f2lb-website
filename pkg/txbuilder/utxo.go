package txbuilder

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/btcsuite/btcd/btcutil/bech32"
	"github.com/safanaj/go-f2lb/pkg/caches/koiosutils"
	"github.com/safanaj/go-f2lb/pkg/cardanotx"
	"github.com/safanaj/go-f2lb/pkg/utils"
)

// UTxO is a payer owned transaction output, tracked by the payer.
//
// It embeds the builder type (cardanotx.UTxO) so it can be passed straight
// to cardanotx.DelegationRequest, and adds a JSON rendering compatible with
// the one of the old implementation (see dump.go and Value).
type UTxO struct {
	cardanotx.UTxO
	BlockTime int64 // creation time of the tx, unix seconds (0 when unknown)
}

// Value is the JSON rendering of the amount held by a UTxO.
//
// The old implementation exposed the Value type of the old Cardano
// library and let encoding/json
// render it with reflection, which produced exactly
//
//	{"Coin":<lovelace>,"MultiAsset":{}}
//
// ("Coin" and "MultiAsset" being the two exported field names of the
// struct of that library, MultiAsset holding only an unexported
// map, hence the empty object: native tokens were never visible in the
// dump). This type reproduces that rendering byte for byte, while keeping
// the native tokens available to Go callers in Assets.
type Value struct {
	Coin   uint64            // lovelace
	Assets []cardanotx.Asset // native tokens, not rendered
}

// MarshalJSON renders the value as the old library Value was rendered.
func (v Value) MarshalJSON() ([]byte, error) {
	type oldValue struct {
		Coin       uint64
		MultiAsset struct{}
	}
	return json.Marshal(oldValue{Coin: v.Coin})
}

// Amount returns the value held by the UTxO.
func (u UTxO) Amount() Value { return Value{Coin: u.Lovelace, Assets: u.Assets} }

// ID returns the "<txhash>#<index>" identifier of the UTxO.
func (u UTxO) ID() string { return u.TxHashHex() + "#" + strconv.Itoa(int(u.Index)) }

// TxHashHex returns the hex encoded tx hash of the UTxO.
func (u UTxO) TxHashHex() string { return hex.EncodeToString(u.TxHash[:]) }

// String returns the UTxO id and its lovelace.
func (u UTxO) String() string { return fmt.Sprintf("%s:%d", u.ID(), u.Lovelace) }

// koiosUTxOToUTxO converts a Koios UTxO into the payer UTxO type.
func koiosUTxOToUTxO(k koiosutils.UTxO) (UTxO, error) {
	k.TxHash = strings.ToLower(k.TxHash)
	u := UTxO{BlockTime: k.BlockTime}
	u.Address = k.Address
	u.Lovelace = k.Lovelace
	if k.TxIndex > 0xffff {
		return u, fmt.Errorf("utxo %s#%d: index out of range", k.TxHash, k.TxIndex)
	}
	u.Index = uint16(k.TxIndex)
	hash, err := hex.DecodeString(k.TxHash)
	if err != nil {
		return u, fmt.Errorf("utxo %s#%d: tx hash: %w", k.TxHash, k.TxIndex, err)
	}
	if len(hash) != len(u.TxHash) {
		return u, fmt.Errorf("utxo %s#%d: tx hash is %d bytes, want %d", k.TxHash, k.TxIndex, len(hash), len(u.TxHash))
	}
	copy(u.TxHash[:], hash)

	policies := make([]string, 0, len(k.Assets))
	for pid := range k.Assets {
		policies = append(policies, pid)
	}
	sort.Strings(policies)
	for _, pid := range policies {
		var policyID [28]byte
		pb, err := hex.DecodeString(pid)
		if err != nil {
			return u, fmt.Errorf("utxo %s: policy id %q: %w", u.ID(), pid, err)
		}
		if len(pb) != len(policyID) {
			return u, fmt.Errorf("utxo %s: policy id %q is %d bytes, want %d", u.ID(), pid, len(pb), len(policyID))
		}
		copy(policyID[:], pb)
		names := make([]string, 0, len(k.Assets[pid]))
		for name := range k.Assets[pid] {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			nb, err := hex.DecodeString(name)
			if err != nil {
				return u, fmt.Errorf("utxo %s: asset name %q: %w", u.ID(), name, err)
			}
			if len(nb) > 32 {
				return u, fmt.Errorf("utxo %s: asset name %q is longer than 32 bytes", u.ID(), name)
			}
			u.Assets = append(u.Assets, cardanotx.Asset{PolicyID: policyID, Name: nb, Quantity: k.Assets[pid][name]})
		}
	}
	return u, nil
}

// parseUTxOHint parses a UTxO hint, the format is
// "<txhash>#<index>|<address>:<lovelace>": a UTxO to add as an extra input
// of the transaction, its whole lovelace amount being sent back to the
// given address by an explicit output (see cardanotx.DelegationRequest.Hint).
func parseUTxOHint(hint string) (*cardanotx.UTxO, error) {
	in, out, ok := strings.Cut(hint, "|")
	if !ok {
		return nil, fmt.Errorf("utxo hint %q: want <txhash>#<index>|<address>:<lovelace>", hint)
	}
	inparts := strings.Split(in, "#")
	outparts := strings.Split(out, ":")
	if len(inparts) != 2 || len(outparts) != 2 {
		return nil, fmt.Errorf("utxo hint %q: want <txhash>#<index>|<address>:<lovelace>", hint)
	}
	hash, err := hex.DecodeString(inparts[0])
	if err != nil || len(hash) != 32 {
		return nil, fmt.Errorf("utxo hint %q: invalid tx hash", hint)
	}
	idx, err := strconv.ParseUint(inparts[1], 10, 16)
	if err != nil {
		return nil, fmt.Errorf("utxo hint %q: invalid tx index", hint)
	}
	amount, err := strconv.ParseUint(outparts[1], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("utxo hint %q: invalid lovelace amount", hint)
	}
	if _, err := common.NewAddress(outparts[0]); err != nil {
		return nil, fmt.Errorf("utxo hint %q: invalid address", hint)
	}
	u := &cardanotx.UTxO{Index: uint16(idx), Address: outparts[0], Lovelace: amount}
	copy(u.TxHash[:], hash)
	return u, nil
}

// stakeKeyHashFromBech32 decodes a bech32 stake key hash (stake_vkh, as
// stored in the secrets) or stake address into its 28 bytes.
func stakeKeyHashFromBech32(bech string) ([28]byte, error) {
	var out [28]byte
	if !strings.HasPrefix(bech, "stake") {
		return out, fmt.Errorf("not a bech32 stake key hash or stake address: %s", bech)
	}
	h, err := utils.Bech32ToHex(bech)
	if err != nil {
		return out, err
	}
	b, err := hex.DecodeString(h)
	if err != nil {
		return out, err
	}
	if len(b) == 29 { // stake address: network byte + key hash
		b = b[1:]
	}
	if len(b) != len(out) {
		return out, fmt.Errorf("stake key hash %q is %d bytes, want %d", bech, len(b), len(out))
	}
	copy(out[:], b)
	return out, nil
}

// payerKeyFromBech32 decodes the bech32 extended private key of the payer
// (addr_xsk): 96 bytes, the first 64 are the ed25519 private key and the
// last 32 the chain code, both unused here beyond the signature.
func payerKeyFromBech32(bech string) ([]byte, error) {
	_, data, err := bech32.DecodeNoLimit(bech)
	if err != nil {
		return nil, err
	}
	key, err := bech32.ConvertBits(data, 5, 8, false)
	if err != nil {
		return nil, err
	}
	if len(key) != 96 {
		return nil, fmt.Errorf("addr_xsk is %d bytes, want 96", len(key))
	}
	return key, nil
}
