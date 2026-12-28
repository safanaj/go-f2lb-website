package txbuilder

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/safanaj/go-f2lb/pkg/cardanotx"
	"github.com/safanaj/go-f2lb/pkg/ccli"
)

// builtTx is the outcome of a successful build.
type builtTx struct {
	Hash    string // tx id, hex
	Hex     string // partially signed transaction, hex
	TTLSlot uint64
	Size    int
	Fee     uint64
}

// buildDelegationTx builds and payer-signs the Conway delegation
// transaction of the stake address saddr to poolid, paid by the given
// payer UTxO (plus the optional hint), with the metadata "F2LB: <member>".
//
// The tip and the protocol parameters are read from the chain source at
// build time; the TTL slot is the tip slot plus txTTLSlots.
func (p *Payer) buildDelegationTx(ctx context.Context, saddr, poolid, member string, utxo UTxO, hint *cardanotx.UTxO) (*builtTx, error) {
	if err := validateMember(member); err != nil {
		return nil, err
	}
	tip, err := p.chain.NodeTip(ctx)
	if err != nil {
		return nil, fmt.Errorf("node tip: %w", err)
	}
	pp, err := p.chain.ProtocolParams(ctx)
	if err != nil {
		return nil, fmt.Errorf("protocol parameters: %w", err)
	}
	p.Info("Building delegation tx", "saddr", saddr, "poolid", poolid, "member", member,
		"utxo", utxo.String(), "hint", hint, "tip", tip)

	req := cardanotx.DelegationRequest{
		PayerAddress: p.secrets.Address,
		StakeAddress: saddr,
		PoolID:       poolid,
		Message:      member,
		Inputs:       []cardanotx.UTxO{utxo.UTxO},
		Hint:         hint,
		TTLSlot:      tip.Slot + txTTLSlots,
		Params:       toCardanotxProtocolParams(pp),
	}
	tx, err := req.Build()
	if err != nil {
		return nil, fmt.Errorf("build: %w", err)
	}
	if err := tx.Sign(p.secrets.XPrvKey); err != nil {
		return nil, fmt.Errorf("sign: %w", err)
	}
	raw, err := tx.Bytes()
	if err != nil {
		return nil, err
	}
	h, err := tx.Hash()
	if err != nil {
		return nil, err
	}
	b := &builtTx{
		Hash:    hex.EncodeToString(h[:]),
		Hex:     hex.EncodeToString(raw),
		TTLSlot: req.TTLSlot,
		Size:    tx.Size(),
		Fee:     tx.Fee(),
	}
	p.Info("Delegation tx built", "hash", b.Hash, "ttl", b.TTLSlot, "size", b.Size, "fee", b.Fee, "member", member)
	return b, nil
}

// toCardanotxProtocolParams converts the node protocol parameters into
// the builder ones.
func toCardanotxProtocolParams(pp *ccli.ProtocolParams) cardanotx.ProtocolParams {
	return cardanotx.ProtocolParams{
		MinFeeA: pp.MinFeeA, MinFeeB: pp.MinFeeB, CoinsPerUtxoByte: pp.CoinsPerUtxoByte,
		MaxTxSize: pp.MaxTxSize, MaxValSize: pp.MaxValSize,
	}
}
