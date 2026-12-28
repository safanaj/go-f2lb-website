package txbuilder

import "encoding/json"

// DumpPayerData is the state of the payer, served by GET /api/v0/dump.payer.
//
// The JSON shape is the one of the old implementation: the keys
// "metadata2utxo", "utxos", "processing", "pending", and each UTxO as an
// object {"utxo": "<txhash>#<index>", "address": ..., "amount": ...,
// "tx_hash": ..., "tx_index": ...}, where amount is rendered as
// {"Coin":<lovelace>,"MultiAsset":{}} (see Value).
type DumpPayerData struct {
	// Metadata2Utxo are the available UTxOs per bucket (member or shared).
	Metadata2Utxo map[string][]UTxO `json:"metadata2utxo"`
	// Utxos are all the available UTxOs.
	Utxos []UTxO `json:"utxos"`
	// Processing are the UTxOs being used to build a transaction.
	Processing []UTxO `json:"processing"`
	// Pending are the UTxOs spent by the transactions in flight, per tx hash.
	Pending map[string][]UTxO `json:"pending"`
}

// utxoToJSONEncodable is the flat JSON rendering of a UTxO.
func utxoToJSONEncodable(u UTxO) map[string]any {
	return map[string]any{
		"utxo":     u.ID(),
		"address":  u.Address,
		"amount":   u.Amount(),
		"tx_hash":  u.TxHashHex(),
		"tx_index": u.Index,
	}
}

func utxosToJSONEncodable(utxos []UTxO) []map[string]any {
	res := make([]map[string]any, 0, len(utxos))
	for _, u := range utxos {
		res = append(res, utxoToJSONEncodable(u))
	}
	return res
}

// MarshalJSON keeps the exact JSON of the old implementation.
func (d DumpPayerData) MarshalJSON() ([]byte, error) {
	type D struct {
		Metadata2Utxo map[string][]map[string]any `json:"metadata2utxo"`
		Utxos         []map[string]any            `json:"utxos"`
		Processing    []map[string]any            `json:"processing"`
		Pending       map[string][]map[string]any `json:"pending"`
	}
	out := D{
		Metadata2Utxo: map[string][]map[string]any{},
		Utxos:         []map[string]any{},
		Processing:    []map[string]any{},
		Pending:       map[string][]map[string]any{},
	}
	for k, v := range d.Metadata2Utxo {
		out.Metadata2Utxo[k] = utxosToJSONEncodable(v)
	}
	for k, v := range d.Pending {
		out.Pending[k] = utxosToJSONEncodable(v)
	}
	out.Utxos = utxosToJSONEncodable(d.Utxos)
	out.Processing = utxosToJSONEncodable(d.Processing)
	return json.Marshal(out)
}
