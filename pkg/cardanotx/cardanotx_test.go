package cardanotx

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blinklabs-io/gouroboros/ledger"
	"github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/btcsuite/btcd/btcutil/bech32"
	"github.com/fxamacker/cbor/v2"
	"golang.org/x/crypto/blake2b"
)

// ---- fixed test data -------------------------------------------------------

func seq(start, n byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = start + byte(i)
	}
	return b
}

func arr32(start byte) (a [32]byte) { copy(a[:], seq(start, 32)); return }
func arr28(start byte) (a [28]byte) { copy(a[:], seq(start, 28)); return }

var (
	payerSeed   = seq(0x00, 32)
	payerKey    = append(ed25519.NewKeyFromSeed(payerSeed), seq(0x40, 32)...) // 96 byte addr_xsk payload: ed25519 key (seed||pub) + chain code
	payerPub    = ed25519.NewKeyFromSeed(payerSeed).Public().(ed25519.PublicKey)
	payerHash   [28]byte
	memberHash  = arr28(0x10)
	poolHash    = arr28(0x30)
	payerStake  = arr28(0x50)
	hintHash    = arr28(0x70)
	hintSeed    = arr32(0x80)
	hintKey     = ed25519.NewKeyFromSeed(hintSeed[:])
	hintPubHash [28]byte

	payerAddr, stakeAddr, poolID, hintAddr string

	policyA = arr28(0xa1)
	policyB = arr28(0xb2)
)

func init() {
	copy(payerHash[:], common.Blake2b224Hash(payerPub).Bytes())
	copy(hintPubHash[:], common.Blake2b224Hash(hintKey.Public().(ed25519.PublicKey)).Bytes())
}

// bech32Encode encodes raw bytes with the btcutil bech32 (BIP-173) encoder.
func bech32Encode(hrp string, data []byte) string {
	conv, err := bech32.ConvertBits(data, 8, 5, true)
	if err != nil {
		panic(err)
	}
	s, err := bech32.Encode(hrp, conv)
	if err != nil {
		panic(err)
	}
	return s
}

// testAddresses builds the bech32 addresses of the test from the fixed key
// hashes: base address 00 (key,key) for the payer, reward address e1 for
// the member, pool id for the pool, enterprise address 06 for the hint
// owner. It cross checks them with gouroboros.
func testAddresses(t *testing.T) (payer, stake, pool, hint string) {
	t.Helper()
	payer = bech32Encode("addr", append(append([]byte{0x01}, payerHash[:]...), payerStake[:]...))
	stake = bech32Encode("stake", append([]byte{0xe1}, memberHash[:]...))
	pool = bech32Encode("pool", poolHash[:])
	hint = bech32Encode("addr", append([]byte{0x61}, hintPubHash[:]...)) // enterprise, mainnet
	if s, err := AddressFromKeyHashes(payerHash, payerStake, common.AddressNetworkMainnet); err != nil || s != payer {
		t.Fatalf("payer address: %s %v != %s", s, err, payer)
	}
	if s, err := StakeAddressFromKeyHash(memberHash, common.AddressNetworkMainnet); err != nil || s != stake {
		t.Fatalf("stake address: %s %v != %s", s, err, stake)
	}
	if p, err := PoolKeyHashFromPoolID(pool); err != nil || p != poolHash {
		t.Fatalf("pool id: %v", err)
	}
	return
}

var params = ProtocolParams{MinFeeA: 44, MinFeeB: 155381, CoinsPerUtxoByte: 4310, MaxTxSize: 16384, MaxValSize: 5000}

func baseRequest() DelegationRequest {
	return DelegationRequest{
		PayerAddress: payerAddr,
		StakeAddress: stakeAddr,
		PoolID:       poolID,
		Message:      "member.alonzo",
		Inputs: []UTxO{
			{TxHash: arr32(0x01), Index: 0, Address: payerAddr, Lovelace: 5_000_000},
			{TxHash: arr32(0xc3), Index: 1, Address: payerAddr, Lovelace: 2_000_000, Assets: []Asset{
				{PolicyID: policyB, Name: []byte("aa"), Quantity: 2},
				{PolicyID: policyA, Name: []byte("b"), Quantity: 1},
				{PolicyID: policyA, Name: []byte{}, Quantity: 7},
			}},
		},
		TTLSlot: 12_345_678,
		Params:  params,
	}
}

func mustBuild(t *testing.T, r DelegationRequest) *Transaction {
	t.Helper()
	tx, err := r.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return tx
}

func mustHex(b []byte, err error) string {
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// txFields splits a transaction into its body map fields and witness set.
type txFields struct {
	raw      []cbor.RawMessage
	body     map[uint]cbor.RawMessage
	witness  cbor.RawMessage
	aux      cbor.RawMessage
	bodyHash [32]byte
}

func splitTx(t *testing.T, raw []byte) *txFields {
	t.Helper()
	f := &txFields{}
	if err := cbor.Unmarshal(raw, &f.raw); err != nil {
		t.Fatalf("tx is not a CBOR array: %v", err)
	}
	if len(f.raw) != 4 {
		t.Fatalf("tx has %d elements, want 4", len(f.raw))
	}
	if err := cbor.Unmarshal(f.raw[0], &f.body); err != nil {
		t.Fatalf("body is not a map: %v", err)
	}
	f.witness, f.aux = f.raw[1], f.raw[3]
	f.bodyHash = blake2b.Sum256(f.raw[0])
	return f
}

func (f *txFields) hex(field uint) string { return strings.ToLower(hex.EncodeToString(f.body[field])) }

// ---- tests -----------------------------------------------------------------

func TestHelpers(t *testing.T) {
	payer, stake, pool, hint := testAddresses(t)
	_ = hint
	h, err := StakeKeyHashFromStakeAddress(stake)
	if err != nil || h != memberHash {
		t.Fatalf("StakeKeyHashFromStakeAddress: %x %v", h, err)
	}
	if _, err := StakeKeyHashFromStakeAddress(payer); err == nil {
		t.Fatal("payment address accepted as stake address")
	}
	if _, err := StakeKeyHashFromStakeAddress(bech32Encode("stake", append([]byte{0xf1}, memberHash[:]...))); err == nil {
		t.Fatal("script stake address accepted")
	}
	p, err := PoolKeyHashFromPoolID(pool)
	if err != nil || p != poolHash {
		t.Fatalf("PoolKeyHashFromPoolID: %x %v", p, err)
	}
	if _, err := PoolKeyHashFromPoolID(stake); err == nil {
		t.Fatal("stake address accepted as pool id")
	}
	// min lovelace for a plain mainnet base address output with mainnet
	// parameters: a2 00 5839 <57 addr bytes> 01 1a <coin> = 67 bytes
	// -> (160 + 67) * 4310
	if m, err := MinLovelaceForOutput(payer, []Asset{{PolicyID: policyA, Name: make([]byte, 32)}}, 4310); err != nil || m == 0 {
		t.Fatalf("MinLovelaceForOutput with tokens: %d %v", m, err)
	}
	if m, err := MinLovelaceForOutput(payer, nil, 4310); err != nil || m != 978_370 {
		t.Fatalf("MinLovelaceForOutput = %d %v, want 978370", m, err)
	}
}

func TestBuildExactCBOR(t *testing.T) {
	payer, stake, pool, _ := testAddresses(t)
	payerAddr, stakeAddr, poolID = payer, stake, pool
	r := baseRequest()
	tx := mustBuild(t, r)
	raw, err := tx.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	f := splitTx(t, raw)

	wantAux := "d90103a100a11902a2a1636d7367817346324c423a206d656d6265722e616c6f6e7a6f"
	if got := strings.ToLower(hex.EncodeToString(f.aux)); got != wantAux {
		t.Fatalf("aux data:\n got %s\nwant %s", got, wantAux)
	}
	auxHash := blake2b.Sum256(f.aux)
	if got, want := f.hex(7), "5820"+strings.ToLower(hex.EncodeToString(auxHash[:])); got != want {
		t.Fatalf("auxiliary_data_hash %s != blake2b256(aux) %s", got, want)
	}
	// the hash in the body is of the AUX data, the tx id is of the body
	if h, _ := tx.Hash(); !bytes.Equal(h[:], f.raw[0][:0]) && h != f.bodyHash {
		t.Fatal("tx.Hash is not blake2b-256 of the body")
	}

	// inputs: #6.258 sorted by tx hash: 01.. then c3..
	in1, in2 := arr32(0x01), arr32(0xc3)
	wantInputs := "d9010282825820" + hex.EncodeToString(in1[:]) + "00825820" + hex.EncodeToString(in2[:]) + "01"
	if got := f.hex(0); got != wantInputs {
		t.Fatalf("inputs:\n got %s\nwant %s", got, wantInputs)
	}
	// certificates: #6.258([[2, [0, stake_key_hash], pool_key_hash]])
	wantCerts := "d901028183028200581c" + hex.EncodeToString(memberHash[:]) + "581c" + hex.EncodeToString(poolHash[:])
	if got := f.hex(4); got != wantCerts {
		t.Fatalf("certificates:\n got %s\nwant %s", got, wantCerts)
	}
	if got, want := f.hex(3), "1a00bc614e"; got != want {
		t.Fatalf("ttl: got %s want %s", got, want)
	}
	// outputs: [change] as a Babbage map {0: addr, 1: [coin, multiasset]}
	var outs []cbor.RawMessage
	if err := cbor.Unmarshal(f.body[1], &outs); err != nil || len(outs) != 1 {
		t.Fatalf("outputs: %v %d", err, len(outs))
	}
	wantOut := "a2005839" + hex.EncodeToString(decodeBech32(t, payer)) +
		"01" + "821a" + fmt.Sprintf("%08x", 7_000_000-tx.Fee()) +
		"a2" + // multiasset, policies sorted: a1.. then b2..
		"581c" + hex.EncodeToString(policyA[:]) + "a2" + // "" (1 byte key) before "b"
		"40" + "07" + "4162" + "01" + // "" (empty name) before "b"
		"581c" + hex.EncodeToString(policyB[:]) + "a1" +
		"426161" + "02"
	if got := strings.ToLower(hex.EncodeToString(outs[0])); got != wantOut {
		t.Fatalf("change output:\n got %s\nwant %s", got, wantOut)
	}
	// fee = min_fee_a * size + min_fee_b with the full witness set in place
	if want := params.MinFeeA*uint64(tx.Size()) + params.MinFeeB; tx.Fee() != want {
		t.Fatalf("fee %d, want %d (size %d)", tx.Fee(), want, tx.Size())
	}
	// placeholders: #6.258 tagged list of 2 zero filled vkey witnesses under key 0
	if got, want := strings.ToLower(hex.EncodeToString(f.witness)), "a100d9010282"+strings.Repeat("825820"+strings.Repeat("00", 32)+"5840"+strings.Repeat("00", 64), 2); got != want {
		t.Fatalf("witness set:\n got %s\nwant %s", got, want)
	}
	if uint64(len(raw)) != params.MinFeeA*0+uint64(tx.Size()) {
		t.Fatalf("Size() %d != len(Bytes()) %d", tx.Size(), len(raw))
	}
	t.Logf("unsigned tx (%d bytes): %s", len(raw), strings.ToLower(hex.EncodeToString(raw)))

	// sign and verify
	if err := tx.Sign(payerKey); err != nil {
		t.Fatal(err)
	}
	signed, err := tx.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	sf := splitTx(t, signed)
	if h, _ := tx.Hash(); !bytes.Equal(sf.raw[0], f.raw[0]) || h != f.bodyHash {
		t.Fatal("Sign changed the body")
	}
	ws := decodeVkeyWitnesses(t, sf.witness)
	if len(ws) != 2 {
		t.Fatalf("witness set decode: %d witnesses", len(ws))
	}
	if len(ws[0][0]) != 32 || len(ws[0][1]) != 64 {
		t.Fatalf("witness sizes: %d %d", len(ws[0][0]), len(ws[0][1]))
	}
	if !bytes.Equal(ws[0][0], payerPub) {
		t.Fatal("witness 0 is not the payer public key")
	}
	if !ed25519.Verify(payerPub, sf.bodyHash[:], ws[0][1]) {
		t.Fatal("ed25519.Verify(payer pubkey, body hash, signature) failed")
	}
	if !bytes.Equal(ws[1][0], make([]byte, 32)) {
		t.Fatal("member placeholder was overwritten")
	}
	t.Logf("signed tx (%d bytes): %s", len(signed), strings.ToLower(hex.EncodeToString(signed)))
}

func to224(a [28]byte) (b common.Blake2b224) { copy(b[:], a[:]); return }

func decodeBech32(t *testing.T, s string) []byte {
	t.Helper()
	_, d, err := bech32.DecodeNoLimit(s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bech32.ConvertBits(d, 5, 8, false)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFeeConvergenceAndBurn(t *testing.T) {
	payer, stake, pool, _ := testAddresses(t)
	payerAddr, stakeAddr, poolID = payer, stake, pool
	_ = baseRequest()
	minAda, _ := MinLovelaceForOutput(payer, nil, params.CoinsPerUtxoByte)

	// fee of the single input transaction below (with its change output in place)
	r := baseRequest()
	r.Inputs = []UTxO{{TxHash: arr32(0x01), Address: payerAddr, Lovelace: 10_000_000}}
	single := mustBuild(t, r)
	// 1. change exactly at the minimum: a change output is created
	r.Inputs[0].Lovelace = single.Fee() + minAda
	tx := mustBuild(t, r)
	if tx.Burned() != 0 || len(tx.outputs) != 1 {
		t.Fatalf("change at minimum: burned %d outputs %d", tx.Burned(), len(tx.outputs))
	}
	if fee := params.MinFeeA*uint64(tx.Size()) + params.MinFeeB; tx.Fee() != fee {
		t.Fatalf("fee %d != min fee %d", tx.Fee(), fee)
	}
	// 2. one lovelace less: dust, no change output, the remainder goes to the fee
	r.Inputs[0].Lovelace = single.Fee() + minAda - 1
	tx = mustBuild(t, r)
	if tx.Burned() == 0 || len(tx.outputs) != 0 {
		t.Fatalf("dust: burned %d outputs %d", tx.Burned(), len(tx.outputs))
	}
	if tx.Fee() != r.Inputs[0].Lovelace {
		t.Fatalf("fee %d != whole balance %d", tx.Fee(), r.Inputs[0].Lovelace)
	}
	if min := params.MinFeeA*uint64(tx.Size()) + params.MinFeeB; tx.Fee() < min {
		t.Fatalf("fee %d below minimum %d", tx.Fee(), min)
	}
	// 3. not enough for the fee
	r.Inputs[0].Lovelace = 1000
	if _, err := r.Build(); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("want ErrInsufficientFunds, got %v", err)
	}
	// 4. dust carrying tokens cannot be burned
	r.Inputs[0].Lovelace = single.Fee() + minAda - 1
	r.Inputs[0].Assets = []Asset{{PolicyID: policyA, Name: []byte("t"), Quantity: 1}}
	if _, err := r.Build(); !errors.Is(err, ErrDustWithAssets) {
		t.Fatalf("want ErrDustWithAssets, got %v", err)
	}
	// 5. exactly the minimum fee and nothing more: no change output, no dust
	r.Inputs[0].Assets = nil
	r.Inputs[0].Lovelace = tx.Fee() - tx.Burned() // min fee of the change-less tx
	tx = mustBuild(t, r)
	if len(tx.outputs) != 0 || tx.Burned() != 0 || tx.Fee() != r.Inputs[0].Lovelace {
		t.Fatalf("zero change: outputs %d burned %d fee %d", len(tx.outputs), tx.Burned(), tx.Fee())
	}
	// 6. limits
	r = baseRequest()
	r.Params.MaxTxSize = 100
	if _, err := r.Build(); !errors.Is(err, ErrTxTooLarge) {
		t.Fatalf("want ErrTxTooLarge, got %v", err)
	}
	r = baseRequest()
	r.Params.MaxValSize = 10
	if _, err := r.Build(); !errors.Is(err, ErrValueTooLarge) {
		t.Fatalf("want ErrValueTooLarge, got %v", err)
	}
	// 7. bad requests
	r = baseRequest()
	r.Message = strings.Repeat("x", 60)
	if _, err := r.Build(); err == nil {
		t.Fatal("long message accepted")
	}
	r = baseRequest()
	r.Inputs = append(r.Inputs, r.Inputs[0])
	if _, err := r.Build(); err == nil {
		t.Fatal("duplicated input accepted")
	}
	if _, err := (DelegationRequest{}).Build(); err == nil {
		t.Fatal("empty request accepted")
	}
}

func TestHintAndSignErrors(t *testing.T) {
	payer, stake, pool, hint := testAddresses(t)
	payerAddr, stakeAddr, poolID = payer, stake, pool
	r := baseRequest()
	r.Hint = &UTxO{TxHash: arr32(0xd4), Index: 3, Address: hint, Lovelace: 1_100_000, Assets: []Asset{{PolicyID: policyB, Name: []byte("h"), Quantity: 5}}}
	tx := mustBuild(t, r)
	raw, _ := tx.Bytes()
	f := splitTx(t, raw)
	if got, want := strings.ToLower(hex.EncodeToString(f.raw[1][:6])), "a100d9010283"; got != want {
		t.Fatalf("witness set header %s, want 3 vkey witnesses (%s)", got, want)
	}
	var outs []cbor.RawMessage
	if err := cbor.Unmarshal(f.body[1], &outs); err != nil || len(outs) != 2 {
		t.Fatalf("outputs %d, want hint + change: %v", len(outs), err)
	}
	wantHint := "a200581d61" + hex.EncodeToString(hintPubHash[:]) + "01821a0010c8e0a1581c" + hex.EncodeToString(policyB[:]) + "a14168" + "05"
	if got := strings.ToLower(hex.EncodeToString(outs[0])); got != wantHint {
		t.Fatalf("hint output:\n got %s\nwant %s", got, wantHint)
	}
	if want := params.MinFeeA*uint64(tx.Size()) + params.MinFeeB; tx.Fee() != want {
		t.Fatalf("fee %d != %d", tx.Fee(), want)
	}
	// change keeps the payer tokens, not the hint ones
	var out map[uint]cbor.RawMessage
	cbor.Unmarshal(outs[1], &out)
	if bytes.Contains(out[1], append([]byte{0x41, byte('h')}, 0x05)) {
		t.Fatal("hint token leaked into the change")
	}
	if !bytes.Contains(outs[0], policyB[:]) {
		t.Fatal("hint token missing from the hint output")
	}
	if !bytes.Contains(out[1], policyA[:]) {
		t.Fatal("payer token missing from the change")
	}
	// wrong key
	if err := tx.Sign(hintKey); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("want ErrKeyMismatch, got %v", err)
	}
	if err := tx.Sign(payerKey[:64]); err != nil { // 64 byte form
		t.Fatal(err)
	}
	if err := tx.Sign(payerKey); err != nil { // 96 byte form, re-sign
		t.Fatal(err)
	}
	signed, _ := tx.Bytes()
	ws := decodeVkeyWitnesses(t, splitTx(t, signed).witness)
	if !ed25519.Verify(payerPub, tx.HashBytes(), ws[0][1]) {
		t.Fatal("payer signature invalid")
	}
	// hint owned by the payer: no extra witness, output back to the payer
	r.Hint.Address = payerAddr
	r.Hint.Lovelace = 1_200_000
	tx = mustBuild(t, r)
	raw, _ = tx.Bytes()
	if got, want := strings.ToLower(hex.EncodeToString(splitTx(t, raw).raw[1][:6])), "a100d9010282"; got != want {
		t.Fatalf("witness set header %s, want 2 vkey witnesses (%s)", got, want)
	}
}

func TestGouroborosRoundTrip(t *testing.T) {
	payer, stake, pool, hint := testAddresses(t)
	payerAddr, stakeAddr, poolID = payer, stake, pool
	r := baseRequest()
	r.Hint = &UTxO{TxHash: arr32(0xd4), Index: 3, Address: hint, Lovelace: 1_000_000}
	tx := mustBuild(t, r)
	if err := tx.Sign(payerKey); err != nil {
		t.Fatal(err)
	}
	raw, _ := tx.Bytes()
	gt, err := ledger.NewTransactionFromCbor(ledger.TxTypeConway, raw)
	if err != nil {
		t.Fatalf("gouroboros decode: %v", err)
	}
	// inputs
	ins := gt.Inputs()
	if len(ins) != 3 || ins[0].Id() != (common.Blake2b256)(arr32(0x01)) || ins[0].Index() != 0 ||
		ins[1].Id() != (common.Blake2b256)(arr32(0xc3)) || ins[1].Index() != 1 ||
		ins[2].Id() != (common.Blake2b256)(arr32(0xd4)) || ins[2].Index() != 3 {
		t.Fatalf("inputs: %v", ins)
	}
	// outputs
	outs := gt.Outputs()
	if len(outs) != 2 {
		t.Fatalf("outputs: %d", len(outs))
	}
	if outs[0].Address().String() != hint || outs[0].Amount().Uint64() != 1_000_000 {
		t.Fatalf("hint output: %s %s", outs[0].Address(), outs[0].Amount())
	}
	change := outs[1]
	if change.Address().String() != payer {
		t.Fatalf("change address %s", change.Address())
	}
	if want := uint64(6_000_000 - tx.Fee()); change.Amount().Uint64() != want {
		t.Fatalf("change %s, want %d", change.Amount(), want)
	}
	ma := change.Assets()
	if ma.Asset(to224(policyA), []byte("b")).Uint64() != 1 ||
		ma.Asset(to224(policyA), nil).Uint64() != 7 ||
		ma.Asset(to224(policyB), []byte("aa")).Uint64() != 2 ||
		len(ma.Policies()) != 2 {
		t.Fatalf("change assets: %s", ma)
	}
	// fee, ttl, certificate, hash
	if gt.Fee().Uint64() != tx.Fee() {
		t.Fatalf("fee %s != %d", gt.Fee(), tx.Fee())
	}
	if gt.TTL() != r.TTLSlot {
		t.Fatalf("ttl %d", gt.TTL())
	}
	certs := gt.Certificates()
	// (common.Credential.Hash() re-hashes the credential in gouroboros: use .Credential)
	if len(certs) != 1 {
		t.Fatalf("certificates: %d", len(certs))
	}
	sd, ok := certs[0].(*common.StakeDelegationCertificate)
	if !ok || sd.CertType != 2 || sd.PoolKeyHash != common.Blake2b224(poolHash) || sd.StakeCredential == nil || sd.StakeCredential.CredType != 0 ||
		!bytes.Equal(sd.StakeCredential.Credential.Bytes(), memberHash[:]) {
		t.Fatalf("certificate: type=%d pool=%x cred=%+v type=%T hash=%x member=%x", sd.CertType, sd.PoolKeyHash, sd.StakeCredential, certs[0], sd.StakeCredential.Hash(), memberHash)
	}
	if h, _ := tx.Hash(); gt.Hash() != (common.Blake2b256)(h) {
		t.Fatalf("hash %s", gt.Hash())
	}
	// metadata: {674: {"msg": ["F2LB: member.alonzo"]}}
	md, ok := gt.Metadata().(common.MetaMap)
	if !ok || len(md.Pairs) != 1 {
		t.Fatalf("metadata: %#v", gt.Metadata())
	}
	l, ok := md.Pairs[0].Key.(common.MetaInt)
	if !ok || l.Value.Uint64() != 674 {
		t.Fatalf("metadata label: %#v", md.Pairs[0].Key)
	}
	m, ok := md.Pairs[0].Value.(common.MetaMap)
	lst, ok2 := m.Pairs[0].Value.(common.MetaList)
	txt, ok3 := lst.Items[0].(common.MetaText)
	if !ok || len(m.Pairs) != 1 || !ok2 || len(lst.Items) != 1 || !ok3 || txt.Value != "F2LB: member.alonzo" {
		t.Fatalf("metadata value: %#v", md.Pairs[0].Value)
	}
	// witness set
	vw := gt.Witnesses().Vkey()
	if len(vw) != 3 || !bytes.Equal(vw[0].Vkey, payerPub) || !ed25519.Verify(payerPub, tx.HashBytes(), vw[0].Signature) {
		t.Fatalf("vkey witnesses: %#v", vw)
	}
	if aux := gt.AuxiliaryData(); aux == nil || len(aux.Cbor()) == 0 || aux.Cbor()[0] != 0xd9 || aux.Cbor()[2] != 0x03 {
		t.Fatalf("auxiliary data not decoded as tag 259 map: %x", aux.Cbor())
	}
	// re-encoding by gouroboros is byte identical
	if !bytes.Equal(gt.(*ledger.ConwayTransaction).Cbor(), raw) {
		t.Fatal("gouroboros re-encoded CBOR differs from ours")
	}
}

// decodeVkeyWitnesses reads field 0 of a witness set, as a plain list or
// as the #6.258 tagged list cardano-cli emits.
func decodeVkeyWitnesses(t *testing.T, witnessSet cbor.RawMessage) [][2][]byte {
	t.Helper()
	var m map[uint]cbor.RawMessage
	if err := cbor.Unmarshal(witnessSet, &m); err != nil || m[0] == nil {
		t.Fatalf("witness set: %v %x", err, witnessSet)
	}
	var tag cbor.RawTag
	var list cbor.RawMessage = m[0]
	if err := cbor.Unmarshal(m[0], &tag); err == nil && tag.Number == cborTagSet {
		list = tag.Content
	}
	var ws [][2][]byte
	if err := cbor.Unmarshal(list, &ws); err != nil {
		t.Fatalf("vkey witnesses: %v %x", err, list)
	}
	return ws
}

// TestCardanoCliReferenceRoundTrip decodes and re-serializes the signed
// transaction with the real Cardano ledger decoder (cardano-cli). It is
// skipped unless F2LB_CARDANO_CLI points to the binary.
func TestCardanoCliReferenceRoundTrip(t *testing.T) {
	cli := os.Getenv("F2LB_CARDANO_CLI")
	if cli == "" {
		t.Skip("F2LB_CARDANO_CLI not set")
	}
	payer, stake, pool, _ := testAddresses(t)
	payerAddr, stakeAddr, poolID = payer, stake, pool
	tx := mustBuild(t, baseRequest())
	if err := tx.Sign(payerKey); err != nil {
		t.Fatal(err)
	}
	raw, _ := tx.Bytes()
	dir := t.TempDir()
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(cli, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cardano-cli %v: %v\n%s", args, err, out)
		}
		return out
	}
	skey, vkey := filepath.Join(dir, "member.skey"), filepath.Join(dir, "member.vkey")
	run("conway", "stake-address", "key-gen", "--signing-key-file", skey, "--verification-key-file", vkey)
	env := map[string]any{"type": "Tx ConwayEra", "description": "", "cborHex": hex.EncodeToString(raw)}
	envBytes, _ := json.Marshal(env)
	txFile, outFile := filepath.Join(dir, "tx.raw"), filepath.Join(dir, "tx.signed")
	if err := os.WriteFile(txFile, envBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	run("conway", "transaction", "sign", "--tx-file", txFile, "--signing-key-file", skey, "--out-file", outFile)
	out, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Type    string `json:"type"`
		CborHex string `json:"cborHex"`
	}
	if err := json.Unmarshal(out, &res); err != nil || res.Type != "Tx ConwayEra" {
		t.Fatalf("signed file: %v %s", err, out)
	}
	resigned, err := hex.DecodeString(res.CborHex)
	if err != nil {
		t.Fatal(err)
	}
	f := splitTx(t, resigned)
	var before = splitTx(t, raw)
	for field, name := range map[uint]string{0: "inputs", 1: "outputs", 2: "fee", 3: "ttl", 4: "certificates", 7: "auxiliary_data_hash"} {
		if !bytes.Equal(f.body[field], before.body[field]) {
			t.Errorf("%s changed: %x -> %x", name, before.body[field], f.body[field])
		}
	}
	var outs []cbor.RawMessage
	cbor.Unmarshal(f.body[1], &outs)
	ws := decodeVkeyWitnesses(t, f.witness)
	report := fmt.Sprintf("\ncardano-cli re-serialized (%s, %d bytes):\n  aux data:          %s\n  inputs:            %s\n  certificates:      %s\n  outputs[0]:        %s\n  fee:               %s\n  ttl:               %s\n  aux data hash:     %s\n  witness set:       %x\n  vkey witnesses:    %d (sizes %d/%d)\n  full tx:           %s",
		res.Type, len(resigned), strings.ToLower(hex.EncodeToString(f.aux)), f.hex(0), f.hex(4), strings.ToLower(hex.EncodeToString(outs[0])),
		f.hex(2), f.hex(3), f.hex(7), f.witness, len(ws), len(ws[0][0]), len(ws[0][1]), strings.ToLower(hex.EncodeToString(resigned)))
	t.Log(report)
	if !bytes.HasPrefix(f.aux, []byte{0xd9, 0x01, 0x03, 0xa1, 0x00, 0xa1, 0x19, 0x02, 0xa2}) {
		t.Error("auxiliary data lost the tag 259 map form")
	}
	if !bytes.HasPrefix(f.body[0], []byte{0xd9, 0x01, 0x02, 0x82, 0x82, 0x58, 0x20}) {
		t.Error("inputs are no longer #6.258([...])")
	}
	for i, o := range outs {
		if !bytes.HasPrefix(o, []byte{0xa2, 0x00, 0x58, 0x39}) {
			t.Errorf("output %d is not a Babbage map %x", i, o)
		}
	}
	if !bytes.Equal(f.raw[0], before.raw[0]) || !bytes.Equal(f.raw[2], before.raw[2]) || !bytes.Equal(f.raw[3], before.raw[3]) {
		t.Error("body / isValid / aux data changed")
	}
	// cardano-cli appends the witness of the given skey and keeps our placeholders
	payerOK, added := false, 0
	for _, w := range ws {
		if bytes.Equal(w[0], payerPub) {
			payerOK = ed25519.Verify(payerPub, f.bodyHash[:], w[1])
		} else if !bytes.Equal(w[1], make([]byte, 64)) {
			added++
		}
	}
	if !payerOK {
		t.Error("payer witness lost or invalid")
	}
	if len(ws) != 3 || added != 1 {
		t.Errorf("want 3 witnesses (payer, member placeholder, member added by cardano-cli), got %d with %d added", len(ws), added)
	}
}
