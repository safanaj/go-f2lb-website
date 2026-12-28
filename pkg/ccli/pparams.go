package ccli

// Protocol parameters needed to build a transaction, read over the
// node-to-client local-state-query (CurrentProtocolParams), replacing
// `cardano-cli query protocol-parameters` and its JSON parsing.

import (
	"context"
	"fmt"

	"github.com/blinklabs-io/gouroboros/ledger/conway"
	"github.com/blinklabs-io/gouroboros/ledger/dijkstra"
	"github.com/blinklabs-io/gouroboros/protocol/localstatequery"
)

// ProtocolParams holds the subset of the current protocol parameters
// that is needed to build (and estimate the fee of) a transaction.
//
// The names follow the ledger parameter names; the cardano-cli JSON
// names are min_fee_a, min_fee_b, utxo_cost_per_byte (AdaPerUtxoByte,
// "coins_per_utxo_size"/"utxo_cost_per_word" in older versions), max_tx_size,
// max_val_size, key_deposit and pool_deposit.
type ProtocolParams struct {
	// MinFeeA is the per-byte part of the minimum fee.
	MinFeeA uint64
	// MinFeeB is the fixed part of the minimum fee.
	MinFeeB uint64
	// CoinsPerUtxoByte is the Lovelace per byte of a UTxO entry
	// (min ada per UTxO, Babbage and later).
	CoinsPerUtxoByte uint64
	// MaxTxSize is the maximum transaction size in bytes.
	MaxTxSize uint64
	// MaxValSize is the maximum size of a value in a transaction output.
	MaxValSize uint64
	// KeyDeposit is the deposit for registering a stake key.
	KeyDeposit uint64
	// PoolDeposit is the deposit for registering a stake pool.
	PoolDeposit uint64
}

// MinFee returns the minimum fee for a transaction of the given size.
func (p *ProtocolParams) MinFee(txSizeBytes uint64) uint64 {
	return p.MinFeeA*txSizeBytes + p.MinFeeB
}

// protocolParamsFromConway copies the parameters of interest out of the
// Conway parameter set (the Dijkstra one embeds it unchanged).
func protocolParamsFromConway(pp *conway.ConwayProtocolParameters) *ProtocolParams {
	return &ProtocolParams{
		MinFeeA:          uint64(pp.MinFeeA),
		MinFeeB:          uint64(pp.MinFeeB),
		CoinsPerUtxoByte: pp.AdaPerUtxoByte,
		MaxTxSize:        uint64(pp.MaxTxSize),
		MaxValSize:       uint64(pp.MaxValueSize),
		KeyDeposit:       uint64(pp.KeyDeposit),
		PoolDeposit:      uint64(pp.PoolDeposit),
	}
}

// protocolParamsFromQuery converts the result of the local-state-query
// CurrentProtocolParams into a ProtocolParams. Only the Conway (and the
// Dijkstra, which extends it) layout is supported: mainnet has been in
// Conway since epoch 507 (2024-06) and the fields of interest did not
// exist in pre-Babbage eras (AdaPerUtxoByte was AdaPerUtxoWord).
func protocolParamsFromQuery(pp any) (*ProtocolParams, error) {
	switch p := pp.(type) {
	case *conway.ConwayProtocolParameters:
		return protocolParamsFromConway(p), nil
	case *dijkstra.DijkstraProtocolParameters:
		return protocolParamsFromConway(&p.ConwayProtocolParameters), nil
	default:
		return nil, fmt.Errorf("unsupported protocol parameters type %T", pp)
	}
}

// GetProtocolParams returns the protocol parameters currently in effect
// on the cardano node reachable on the configured socket(s), queried
// over the node-to-client protocol (local-state-query CurrentProtocolParams
// on the acquired volatile tip). There is no cardano-cli fallback.
func GetProtocolParams(ctx context.Context) (*ProtocolParams, error) {
	var params *ProtocolParams
	err := queryVolatileTipOverSockets(ctx, func(lsq *localstatequery.Client) error {
		pp, err := lsq.GetCurrentProtocolParams()
		if err != nil {
			return fmt.Errorf("GetCurrentProtocolParams: %w", err)
		}
		params, err = protocolParamsFromQuery(pp)
		return err
	})
	if err != nil {
		return nil, err
	}
	return params, nil
}
