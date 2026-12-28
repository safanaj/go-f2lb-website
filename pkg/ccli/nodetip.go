package ccli

import "encoding/json"

// NodeTip holds the tip information of a cardano node, as returned by
// `cardano-cli query tip`.
//
// It replaces the type of the same name previously imported from an
// external Cardano library: field names are kept identical, so
// callers (e.g. pkg/txbuilder) keep compiling unchanged.
type NodeTip struct {
	Block uint64 `json:"block"`
	Hash  string `json:"hash,omitempty"`
	Epoch uint64 `json:"epoch"`
	Slot  uint64 `json:"slot"`
}

// parseNodeTip parses the JSON output of `cardano-cli query tip`.
// Unknown fields (e.g. "era", "hash", "syncProgress") are ignored.
func parseNodeTip(out string) (*NodeTip, error) {
	tip := &NodeTip{}
	if err := json.Unmarshal([]byte(out), tip); err != nil {
		return nil, err
	}
	return tip, nil
}
