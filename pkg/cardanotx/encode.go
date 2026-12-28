package cardanotx

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"

	"github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/fxamacker/cbor/v2"
	"golang.org/x/crypto/blake2b"
)

// encMode is the canonical CBOR encoder (definite lengths, smallest
// integers, map keys sorted by encoded length then bytewise, as in RFC 8949
// §4.2.1) used for every hand encoded structure.
var encMode cbor.EncMode

func init() {
	var err error
	encMode, err = cbor.CanonicalEncOptions().EncMode()
	if err != nil {
		panic("cardanotx: canonical cbor enc mode: " + err.Error())
	}
}

// canonicalLess is the order of Cardano sets and maps: shorter encoded key
// first, then bytewise.
func canonicalLess(a, b []byte) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return bytes.Compare(a, b) < 0
}

func mustEncode(v any) []byte {
	b, err := encMode.Marshal(v)
	if err != nil {
		panic("cardanotx: cbor encode: " + err.Error())
	}
	return b
}

// tagged wraps content in a CBOR tag.
func tagged(tag uint64, content []byte) []byte {
	return mustEncode(cbor.Tag{Number: tag, Content: cbor.RawMessage(content)})
}

// transaction_input = [transaction_id : bytes(32), index : uint .size 2],
// field 0 of the body is set<transaction_input> = #6.258([* input]).
func encodeInputs(in []transactionInput) ([]byte, error) {
	items := make([]any, len(in))
	for i, t := range in {
		if t.index > 0xffff {
			return nil, fmt.Errorf("input %d: index %d exceeds 16 bits", i, t.index)
		}
		items[i] = []any{t.txHash, t.index}
	}
	return tagged(cborTagSet, mustEncode(items)), nil
}

// delegation_to_stake_pool_cert = (2, [0, addr_keyhash], pool_key_hash),
// wrapped in nonempty_oset<certificate> = #6.258([+ certificate]).
func encodeCertificates(stakeKeyHash, poolKeyHash [28]byte) ([]byte, error) {
	cert := mustEncode([]any{2, []any{0, stakeKeyHash}, poolKeyHash})
	return tagged(cborTagSet, mustEncode([]any{cbor.RawMessage(cert)})), nil
}

// auxiliary_data_map = #6.259({0: metadata}),
// metadata = {674: {"msg": ["<message>"]}}.
func encodeAuxData(message string) ([]byte, error) {
	if len(message) > 64 { // metadatum text .size (0 .. 64)
		return nil, fmt.Errorf("message too long: %q is %d bytes, the limit is 64 including the %q prefix", message, len(message), MessagePrefix)
	}
	metadata := mustEncode(map[uint]any{
		MetadataLabel: map[string][]string{"msg": {message}},
	})
	return tagged(cborTagAuxData, mustEncode(map[uint]cbor.RawMessage{0: metadata})), nil
}

// assetBag aggregates native tokens by policy id and asset name.
type assetBag map[[28]byte]map[string]uint64

func newAssetBag() assetBag { return assetBag{} }

func (b assetBag) add(assets []Asset) error {
	for _, a := range assets {
		if a.Quantity == 0 {
			continue
		}
		if len(a.Name) > 32 {
			return fmt.Errorf("asset name %x is %d bytes, max 32", a.Name, len(a.Name))
		}
		if b[a.PolicyID] == nil {
			b[a.PolicyID] = map[string]uint64{}
		}
		sum := new(bigInt).SetU(b[a.PolicyID][string(a.Name)]).addU(a.Quantity)
		if sum.overflows() {
			return fmt.Errorf("asset %x.%x quantity overflows uint64", a.PolicyID, a.Name)
		}
		b[a.PolicyID][string(a.Name)] = sum.u64()
	}
	return nil
}

func (b assetBag) len() int {
	n := 0
	for _, m := range b {
		n += len(m)
	}
	return n
}

// multiasset<a0> = {* policy_id => {+ asset_name => a0}}, keys in canonical
// order (shorter encoded key first, then bytewise).
func (b assetBag) encodeMultiAsset() ([]byte, error) {
	policies := make([][28]byte, 0, len(b))
	for p := range b {
		if len(b[p]) == 0 {
			continue
		}
		policies = append(policies, p)
	}
	sort.Slice(policies, func(i, j int) bool { return bytes.Compare(policies[i][:], policies[j][:]) < 0 })
	if len(policies) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	buf.Write(cborHead(5, len(policies)))
	for _, p := range policies {
		buf.Write(mustEncode(p[:]))
		names := make([]string, 0, len(b[p]))
		for n := range b[p] {
			names = append(names, n)
		}
		sort.Slice(names, func(i, j int) bool {
			return canonicalLess(mustEncode([]byte(names[i])), mustEncode([]byte(names[j])))
		})
		buf.Write(cborHead(5, len(names)))
		for _, n := range names {
			buf.Write(mustEncode([]byte(n)))
			buf.Write(mustEncode(b[p][n]))
		}
	}
	return buf.Bytes(), nil
}

// value = coin / [coin, multiasset<positive_coin>]
func encodeValue(lovelace uint64, assets assetBag) ([]byte, error) {
	ma, err := assets.encodeMultiAsset()
	if err != nil {
		return nil, err
	}
	if ma == nil {
		return mustEncode(lovelace), nil
	}
	return mustEncode([]any{lovelace, cbor.RawMessage(ma)}), nil
}

// babbage_transaction_output = {0: address, 1: value}
func encodeOutput(addrBytes []byte, lovelace uint64, assets assetBag) ([]byte, error) {
	value, err := encodeValue(lovelace, assets)
	if err != nil {
		return nil, err
	}
	return mustEncode(map[uint]cbor.RawMessage{0: mustEncode(addrBytes), 1: value}), nil
}

// encodeOutputWithMin encodes the output and returns it with the minimum
// lovelace it must hold.
func encodeOutputWithMin(addrBytes []byte, lovelace uint64, assets assetBag, coinsPerUtxoByte uint64) (out []byte, minAda uint64, err error) {
	out, err = encodeOutput(addrBytes, lovelace, assets)
	if err != nil {
		return nil, 0, err
	}
	return out, minLovelace(addrBytes, assets, coinsPerUtxoByte), nil
}

// decodeOutputParts splits a Babbage output into its address and value.
func decodeOutputParts(out []byte) (addr, value []byte, err error) {
	var m map[uint]cbor.RawMessage
	if err := cbor.Unmarshal(out, &m); err != nil {
		return nil, nil, err
	}
	a, v := m[0], m[1]
	if a == nil || v == nil {
		return nil, nil, errors.New("output is not a Babbage map with fields 0 and 1")
	}
	return a, v, nil
}

// MinLovelaceForOutput returns the minimum lovelace that an output to the
// bech32 address holding the given native tokens must carry:
// (160 + output_cbor_size) * coinsPerUtxoByte.
func MinLovelaceForOutput(address string, assets []Asset, coinsPerUtxoByte uint64) (uint64, error) {
	addr, err := common.NewAddress(address)
	if err != nil {
		return 0, err
	}
	addrBytes, err := addr.Bytes()
	if err != nil {
		return 0, err
	}
	bag := newAssetBag()
	if err := bag.add(assets); err != nil {
		return 0, err
	}
	return minLovelace(addrBytes, bag, coinsPerUtxoByte), nil
}

// minLovelace computes the fixed point of the min-UTxO rule: the output size
// depends on the encoding of the lovelace amount itself.
func minLovelace(addrBytes []byte, bag assetBag, coinsPerUtxoByte uint64) uint64 {
	lovelace := uint64(0)
	for i := 0; i < 8; i++ {
		out, err := encodeOutput(addrBytes, lovelace, bag)
		if err != nil {
			return 0
		}
		next := (MinUtxoConstant + uint64(len(out))) * coinsPerUtxoByte
		if next == lovelace {
			return lovelace
		}
		lovelace = next
	}
	return lovelace
}

// transaction_witness_set = {0: #6.258([vkeywitness])} with n zero filled
// placeholders of the exact size of real witnesses. The list is tagged like
// the ledger does when it re-serializes a transaction (nonempty_list<a0> =
// #6.258([+ a0]) / [+ a0]), so the size used for the fee is the one of the
// canonical form.
func encodeWitnessSet(n int) ([]byte, error) {
	if n < 1 || n > 0xff {
		return nil, fmt.Errorf("invalid number of vkey witnesses %d", n)
	}
	vkeys := make([]any, n)
	for i := range vkeys {
		vkeys[i] = []any{make([]byte, ed25519.PublicKeySize), make([]byte, ed25519.SignatureSize)}
	}
	return mustEncode(map[uint]cbor.RawMessage{0: tagged(cborTagSet, mustEncode(vkeys))}), nil
}

// transaction_body as a map with fields 0 inputs, 1 outputs, 2 fee, 3 ttl,
// 4 certificates and 7 auxiliary_data_hash.
func encodeBody(inputsCbor []byte, outputs [][]byte, fee, ttl uint64, certsCbor, auxData []byte) ([]byte, error) {
	outs := make([]any, len(outputs))
	for i, o := range outputs {
		outs[i] = cbor.RawMessage(o)
	}
	body := map[uint]cbor.RawMessage{
		0: inputsCbor,
		1: mustEncode(outs),
		2: mustEncode(fee),
		3: mustEncode(ttl),
		4: certsCbor,
		7: mustEncode(auxDataHash(auxData)),
	}
	return mustEncode(body), nil
}

func auxDataHash(auxData []byte) [32]byte { return blake2b.Sum256(auxData) }

// cborHead returns the definite head of a major type and argument.
func cborHead(major byte, n int) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n <= 0xff:
		return []byte{major<<5 | 24, byte(n)}
	case n <= 0xffff:
		return binary.BigEndian.AppendUint16([]byte{major<<5 | 25}, uint16(n))
	case n <= 0xffffffff:
		return binary.BigEndian.AppendUint32([]byte{major<<5 | 26}, uint32(n))
	default:
		return binary.BigEndian.AppendUint64([]byte{major<<5 | 27}, uint64(n))
	}
}
