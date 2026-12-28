package koiosutils

import (
	"fmt"

	koios "github.com/cardano-community/koios-go-client/v4"
)

// UTxO is an unspent transaction output of an address, as returned by
// the Koios `/address_info` endpoint (`utxo_set`).
type UTxO struct {
	// TxHash is the hex-encoded (32 bytes) hash of the transaction
	// that created the output.
	TxHash string `json:"tx_hash"`
	// TxIndex is the index of the output in the transaction.
	TxIndex uint32 `json:"tx_index"`
	// Address is the bech32 address owning the output.
	Address string `json:"address"`
	// BlockTime is the unix time of the block containing the transaction.
	BlockTime int64 `json:"block_time"`
	// Lovelace is the ADA amount of the output, in Lovelace.
	Lovelace uint64 `json:"lovelace"`
	// Assets are the native tokens of the output: policy id (hex) ->
	// asset name (hex) -> quantity. It is nil when the output carries
	// only ADA.
	Assets map[string]map[string]uint64 `json:"assets,omitempty"`
}

// HasOnlyLovelace reports whether the output carries no native token.
func (u *UTxO) HasOnlyLovelace() bool { return len(u.Assets) == 0 }

// GetUTxOs returns the whole UTxO set of a (bech32) address, with the
// native tokens of each output. An unknown or empty address yields an
// empty slice and no error.
func (kc *KoiosClient) GetUTxOs(address string) ([]UTxO, error) {
	opts := kc.k.NewRequestOptions()
	res, err := kc.k.GetAddressInfo(kc.ctx, koios.Address(address), opts)
	if err != nil {
		return nil, err
	}
	// GetAddressInfo leaves Data nil when the address has no UTxOs
	// (Koios answers an empty array).
	if res.Data == nil {
		return []UTxO{}, nil
	}
	utxos := make([]UTxO, 0, len(res.Data.UTxOs))
	for _, u := range res.Data.UTxOs {
		out := UTxO{
			TxHash:    string(u.TxHash),
			TxIndex:   uint32(u.TxIndex),
			BlockTime: u.BlockTime.Unix(),
		}
		if u.Address != nil {
			out.Address = string(*u.Address)
		} else {
			out.Address = string(res.Data.Address)
		}
		if !u.Value.IsInteger() || u.Value.IsNegative() || !u.Value.BigInt().IsUint64() {
			return nil, fmt.Errorf("utxo %s#%d: invalid lovelace value %s", out.TxHash, out.TxIndex, u.Value.String())
		}
		lovelace := u.Value.BigInt().Uint64()
		out.Lovelace = lovelace
		for _, a := range u.AssetList {
			if !a.Quantity.IsInteger() || a.Quantity.IsNegative() || !a.Quantity.BigInt().IsUint64() {
				return nil, fmt.Errorf("utxo %s#%d: invalid quantity %s for asset %s%s",
					out.TxHash, out.TxIndex, a.Quantity.String(), a.PolicyID, a.AssetName)
			}
			q := a.Quantity.BigInt().Uint64()
			if out.Assets == nil {
				out.Assets = make(map[string]map[string]uint64)
			}
			if out.Assets[string(a.PolicyID)] == nil {
				out.Assets[string(a.PolicyID)] = make(map[string]uint64)
			}
			out.Assets[string(a.PolicyID)][string(a.AssetName)] = q
		}
		utxos = append(utxos, out)
	}
	return utxos, nil
}
