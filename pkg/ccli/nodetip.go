package ccli

// NodeTip holds the tip information of a cardano node, with the same
// fields as the output of `cardano-cli query tip` minus "era" and
// "syncProgress".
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
