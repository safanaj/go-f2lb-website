// Package cardanotx builds, signs and serializes a Conway era stake
// delegation transaction.
//
// It uses gouroboros ledger types for what that library parses (addresses,
// pool ids, and decoding back the transaction we produce) and hand encoded
// canonical CBOR (github.com/fxamacker/cbor/v2) for the wire structures that
// gouroboros v0.219.0 can only decode: it has no encoder for the
// Babbage output map, the transaction body map, the Alonzo auxiliary data
// map or a programmatically built Conway witness set.
//
// The wire format follows the Conway CDDL (eras/conway/impl/cddl/data/
// conway.cddl, copied in pkg/txbuilder/testdata/conway.cddl):
//
//	transaction    = [body, witness_set, true, auxiliary_data]
//	body           = {0: #6.258([inputs]), 1: [outputs], 2: fee, 3: ttl,
//	                    4: #6.258([certificates]), 7: auxiliary_data_hash}
//	output         = {0: address, 1: value}                  (Babbage map form)
//	certificate    = [2, [0, stake_key_hash], pool_key_hash] (delegation)
//	auxiliary_data = #6.259({0: {674: {"msg": ["F2LB: <member>"]}}})
//	vkeywitness    = [pubkey(32), signature(64)]
//
// The transaction produced is PARTIALLY signed: the payer adds its vkey
// witness here, the member adds the stake certificate witness with their own
// wallet before submission.
package cardanotx

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"math/big"
	"sort"

	"github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/fxamacker/cbor/v2"
	"golang.org/x/crypto/blake2b"
)

// Errors returned by Build and Sign. They are wrapped with context.
var (
	ErrInsufficientFunds = errors.New("inputs cannot cover fee and outputs")
	ErrTxTooLarge        = errors.New("transaction exceeds MaxTxSize")
	ErrValueTooLarge     = errors.New("output value exceeds MaxValSize")
	ErrDustWithAssets    = errors.New("change below minimum lovelace but carries native tokens")
	ErrKeyMismatch       = errors.New("signing key does not match the payer address")
)

const (
	cborTagSet     = 258 // #6.258: set<transaction_input>, nonempty_oset<certificate>
	cborTagAuxData = 259 // #6.259: auxiliary_data_map
	MetadataLabel  = 674 // transaction metadata label of the delegation message
	MessagePrefix  = "F2LB: "
	// VkeyWitnessSize is the encoded size of a vkey witness: array header,
	// 32 byte public key and 64 byte signature, always.
	VkeyWitnessSize = 1 + (1 + 32) + (1 + 64)
	// MinUtxoConstant is the constant of the min-UTxO rule:
	// min_lovelace = (MinUtxoConstant + output_cbor_size) * coins_per_utxo_byte
	MinUtxoConstant  = 160
	maxFeeIterations = 32
)

// ProtocolParams are the protocol parameters needed to build and balance
// the transaction.
type ProtocolParams struct {
	MinFeeA, MinFeeB      uint64 // min fee = MinFeeA*tx_size + MinFeeB
	CoinsPerUtxoByte      uint64 // min lovelace = (160 + output size) * CoinsPerUtxoByte
	MaxTxSize, MaxValSize uint64 // bytes; 0 disables the corresponding check
}

// Asset is a native token held by a UTxO.
type Asset struct {
	PolicyID [28]byte // script hash (policy id), 28 bytes
	Name     []byte   // asset name, 0..32 bytes
	Quantity uint64
}

// UTxO is a transaction input as seen on chain.
type UTxO struct {
	TxHash   [32]byte
	Index    uint16
	Address  string // bech32
	Lovelace uint64
	Assets   []Asset
}

// DelegationRequest describes the transaction to build.
type DelegationRequest struct {
	PayerAddress string // bech32, owns Inputs and receives the change
	StakeAddress string // bech32 stake address of the member (key hash credential)
	PoolID       string // bech32 pool id
	Message      string // metadata 674 "msg", stored as "F2LB: <Message>"
	Inputs       []UTxO // payer owned
	Hint         *UTxO  // optional extra input; an output of the same value goes back to Hint.Address and needs one more vkey witness
	TTLSlot      uint64 // absolute slot
	Params       ProtocolParams
}

// Transaction is a built (and possibly payer-signed) Conway delegation
// transaction. Create it with DelegationRequest.Build.
type Transaction struct {
	body       []byte
	witnessSet []byte
	auxData    []byte
	outputs    [][]byte // encoded outputs, in body order
	fee        uint64
	vkeys      int // number of vkey witnesses (all placeholders until signed)
	payerAddr  common.Address
	signed     bool
	burned     uint64 // lovelace added to the fee instead of a dust change
}

// Build validates the request and returns the unsigned transaction. The body
// is final; the witness set holds zero filled placeholders (one vkey witness
// for the payer, one for the member's stake key, one more for a Hint input
// owned by another address) so that the fee is computed on the exact size
// the transaction will have when submitted.
//
// Balancing: the change output pays PayerAddress with
// sum(inputs) - fee - hint value. A positive change below the minimum
// lovelace for a UTxO is added to the fee instead (no dust output); a
// negative change is an error. Native tokens of the inputs are forwarded
// to the change output (Hint tokens to the hint output).
func (r DelegationRequest) Build() (*Transaction, error) {
	payerAddr, err := common.NewAddress(r.PayerAddress)
	if err != nil {
		return nil, fmt.Errorf("payer address: %w", err)
	}
	if payerAddr.PaymentAddress() == nil {
		return nil, errors.New("payer address has no payment part")
	}
	payerBytes, err := payerAddr.Bytes()
	if err != nil {
		return nil, fmt.Errorf("payer address: %w", err)
	}
	stakeKeyHash, err := StakeKeyHashFromStakeAddress(r.StakeAddress)
	if err != nil {
		return nil, err
	}
	poolKeyHash, err := PoolKeyHashFromPoolID(r.PoolID)
	if err != nil {
		return nil, err
	}
	if len(r.Inputs) == 0 {
		return nil, errors.New("no inputs")
	}
	if r.Params.MinFeeA == 0 && r.Params.MinFeeB == 0 {
		return nil, errors.New("protocol parameters not set")
	}
	if r.Params.CoinsPerUtxoByte == 0 {
		return nil, errors.New("CoinsPerUtxoByte not set")
	}

	inputs := make([]transactionInput, 0, len(r.Inputs)+1)
	payerLovelace := new(big.Int)
	changeAssets := newAssetBag()
	for i := range r.Inputs {
		in := &r.Inputs[i]
		inputs = append(inputs, transactionInput{in.TxHash, uint64(in.Index)})
		if err := addChecked(payerLovelace, in.Lovelace); err != nil {
			return nil, fmt.Errorf("input %d lovelace: %w", i, err)
		}
		if err := changeAssets.add(in.Assets); err != nil {
			return nil, fmt.Errorf("input %d assets: %w", i, err)
		}
	}

	// Fixed outputs (hint change) and the vkey witness count.
	var fixed [][]byte
	hintLovelace := new(big.Int)
	vkeys := 2 // payer + member stake key
	if h := r.Hint; h != nil {
		inputs = append(inputs, transactionInput{h.TxHash, uint64(h.Index)})
		if err := addChecked(hintLovelace, h.Lovelace); err != nil {
			return nil, fmt.Errorf("hint lovelace: %w", err)
		}
		hintAssets := newAssetBag()
		if err := hintAssets.add(h.Assets); err != nil {
			return nil, fmt.Errorf("hint assets: %w", err)
		}
		hintAddr, err := common.NewAddress(h.Address)
		if err != nil {
			return nil, fmt.Errorf("hint address: %w", err)
		}
		hintBytes, err := hintAddr.Bytes()
		if err != nil {
			return nil, fmt.Errorf("hint address: %w", err)
		}
		out, err := encodeOutput(hintBytes, h.Lovelace, hintAssets)
		if err != nil {
			return nil, fmt.Errorf("hint output: %w", err)
		}
		if min := minLovelace(hintBytes, hintAssets, r.Params.CoinsPerUtxoByte); h.Lovelace < min {
			return nil, fmt.Errorf("hint output lovelace %d is below the minimum %d", h.Lovelace, min)
		}
		fixed = append(fixed, out)
		if h.Address != r.PayerAddress {
			vkeys++
		}
	}
	// A set<transaction_input>: sorted by (tx hash, index), no duplicates.
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].less(inputs[j]) })
	for i := 1; i < len(inputs); i++ {
		if inputs[i] == inputs[i-1] {
			return nil, fmt.Errorf("duplicated input %#x#%d", inputs[i].txHash, inputs[i].index)
		}
	}

	auxData, err := encodeAuxData(MessagePrefix + r.Message)
	if err != nil {
		return nil, err
	}
	inputsCbor, err := encodeInputs(inputs)
	if err != nil {
		return nil, err
	}
	certsCbor, err := encodeCertificates(stakeKeyHash, poolKeyHash)
	if err != nil {
		return nil, err
	}
	witnessSet, err := encodeWitnessSet(vkeys)
	if err != nil {
		return nil, err
	}

	// balance is what is left to the payer before the fee.
	balance := new(big.Int).Sub(payerLovelace, hintLovelace)
	if balance.Sign() < 0 {
		return nil, fmt.Errorf("%w: hint returns more lovelace than it provides", ErrInsufficientFunds)
	}

	var (
		fee      uint64
		outputs  [][]byte
		body     []byte
		noChange bool // fee consumes the whole balance, no change output
	)
	for iter := 0; ; iter++ {
		if iter > maxFeeIterations {
			return nil, errors.New("fee did not converge")
		}
		outputs = outputs[:0]
		outputs = append(outputs, fixed...)
		switch change := new(big.Int).Sub(balance, new(big.Int).SetUint64(fee)); {
		case noChange:
		case change.Sign() < 0:
			return nil, fmt.Errorf("%w: fee %d exceeds the available %s lovelace", ErrInsufficientFunds, fee, balance)
		case change.Sign() == 0:
			if changeAssets.len() > 0 {
				return nil, fmt.Errorf("%w: no change output to carry %d native tokens", ErrInsufficientFunds, changeAssets.len())
			}
			noChange = true
		default:
			out, minAda, err := encodeOutputWithMin(payerBytes, change.Uint64(), changeAssets, r.Params.CoinsPerUtxoByte)
			if err != nil {
				return nil, err
			}
			if change.Uint64() < minAda {
				if changeAssets.len() > 0 {
					return nil, fmt.Errorf("%w: change %d < minimum %d", ErrDustWithAssets, change.Uint64(), minAda)
				}
				noChange = true
			} else {
				outputs = append(outputs, out)
			}
		}
		if body, err = encodeBody(inputsCbor, outputs, fee, r.TTLSlot, certsCbor, auxData); err != nil {
			return nil, err
		}
		size := uint64(len(body)+len(witnessSet)+len(auxData)) + 2 // + array header + true
		minFee := new(big.Int).Add(
			new(big.Int).Mul(big.NewInt(0).SetUint64(r.Params.MinFeeA), big.NewInt(0).SetUint64(size)),
			new(big.Int).SetUint64(r.Params.MinFeeB),
		)
		if !minFee.IsUint64() {
			return nil, errors.New("minimum fee overflows uint64")
		}
		target := minFee.Uint64()
		if noChange {
			target = balance.Uint64() // fee takes everything that is left
			if target < minFee.Uint64() {
				return nil, fmt.Errorf("%w: %s lovelace available, minimum fee %s", ErrInsufficientFunds, balance, minFee)
			}
		}
		if target == fee {
			var burned uint64
			if noChange { // the fee is above the minimum only by what a dust change added to it
				burned = fee - minFee.Uint64()
			}
			t := &Transaction{
				body: body, witnessSet: witnessSet, auxData: auxData,
				outputs: outputs, fee: fee, vkeys: vkeys, burned: burned, payerAddr: payerAddr,
			}
			if err := t.checkLimits(r.Params); err != nil {
				return nil, err
			}
			return t, nil
		}
		fee = target
	}
}

// checkLimits enforces MaxTxSize and MaxValSize (0 disables the check).
func (t *Transaction) checkLimits(p ProtocolParams) error {
	if p.MaxTxSize > 0 && uint64(len(t.body)+len(t.witnessSet)+len(t.auxData)+2) > p.MaxTxSize {
		return fmt.Errorf("%w: %d > %d", ErrTxTooLarge, t.Size(), p.MaxTxSize)
	}
	if p.MaxValSize > 0 {
		for i, out := range t.outputs {
			_, value, err := decodeOutputParts(out)
			if err != nil {
				return err
			}
			if uint64(len(value)) > p.MaxValSize {
				return fmt.Errorf("%w: output %d value is %d bytes, max %d", ErrValueTooLarge, i, len(value), p.MaxValSize)
			}
		}
	}
	return nil
}

// Signed reports whether the payer vkey witness is in place.
func (t *Transaction) Signed() bool { return t.signed }

// Sign adds the vkey witness of the payer. payerXPrvKey is a cardano
// extended private key (addr_xsk: 96 bytes, the first 64 are the ed25519
// private key) or a plain 64 byte ed25519 private key. The signature is
// plain ed25519 over the blake2b-256 hash of the transaction body. The key
// must match the payment key hash of the payer address.
func (t *Transaction) Sign(payerXPrvKey []byte) error {
	if len(payerXPrvKey) != 96 && len(payerXPrvKey) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid payer key size %d: want 96 (addr_xsk) or %d (ed25519 private key)", len(payerXPrvKey), ed25519.PrivateKeySize)
	}
	if len(t.body) == 0 {
		return errors.New("empty transaction")
	}
	// Rebuild the key from the seed: the public key half of the stored key
	// is then always consistent with it.
	priv := ed25519.NewKeyFromSeed(payerXPrvKey[:ed25519.SeedSize])
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return errors.New("cannot derive the payer public key")
	}
	if common.Blake2b224Hash(pub) != t.payerAddr.PaymentKeyHash() {
		return ErrKeyMismatch
	}
	sig := ed25519.Sign(priv, t.HashBytes())
	// The payer witness is the first of the list: 82 5820 <pubkey> 5840 <sig>.
	// The placeholder already carries the headers, only the bytes change.
	w := t.witnessSet[6:] // skip a1 00 d9 01 02 <list head>
	copy(w[3:], pub)
	copy(w[3+ed25519.PublicKeySize+2:], sig)
	t.signed = true
	return nil
}

// Bytes returns the full transaction CBOR: [body, witness_set, true,
// auxiliary_data]. Before Sign the payer witness is a zero filled
// placeholder: such a transaction is for inspection only and will be
// rejected by the node if submitted.
func (t *Transaction) Bytes() ([]byte, error) {
	if len(t.body) == 0 {
		return nil, errors.New("empty transaction")
	}
	return encMode.Marshal([]any{cbor.RawMessage(t.body), cbor.RawMessage(t.witnessSet), true, cbor.RawMessage(t.auxData)})
}

// Size returns the size in bytes of the full transaction.
func (t *Transaction) Size() int {
	return len(t.body) + len(t.witnessSet) + len(t.auxData) + 2
}

// Fee returns the fee in lovelace.
func (t *Transaction) Fee() uint64 { return t.fee }

// Burned returns the lovelace of a dust change that was added to the fee
// (0 when a regular change output was created).
func (t *Transaction) Burned() uint64 { return t.burned }

// Body returns the serialized transaction body.
func (t *Transaction) Body() []byte { return t.body }

// AuxData returns the serialized auxiliary data.
func (t *Transaction) AuxData() []byte { return t.auxData }

// Hash returns the transaction id: blake2b-256 of the body.
func (t *Transaction) Hash() ([32]byte, error) {
	if len(t.body) == 0 {
		return [32]byte{}, errors.New("empty transaction")
	}
	return blake2b.Sum256(t.body), nil
}

// HashBytes is Hash without the error (nil on an empty transaction).
func (t *Transaction) HashBytes() []byte {
	h, err := t.Hash()
	if err != nil {
		return nil
	}
	return h[:]
}

func addChecked(sum *big.Int, v uint64) error {
	if !sum.IsUint64() {
		return ErrInsufficientFunds
	}
	next := new(big.Int).Add(sum, new(big.Int).SetUint64(v))
	if !next.IsUint64() {
		return errors.New("sum overflows uint64")
	}
	sum.Set(next)
	return nil
}

// transactionInput is [transaction_id, index].
type transactionInput struct {
	txHash [32]byte
	index  uint64
}

func (a transactionInput) less(b transactionInput) bool {
	if c := bytes.Compare(a.txHash[:], b.txHash[:]); c != 0 {
		return c < 0
	}
	return a.index < b.index
}
