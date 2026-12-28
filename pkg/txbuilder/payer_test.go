package txbuilder

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
	"github.com/blinklabs-io/gouroboros/ledger"
	"github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/btcsuite/btcd/btcutil/bech32"
	"github.com/go-logr/logr"

	"github.com/safanaj/go-f2lb/pkg/caches/koiosutils"
	"github.com/safanaj/go-f2lb/pkg/cardanotx"
	"github.com/safanaj/go-f2lb/pkg/ccli"
)

// ---------------------------------------------------------------------------
// helpers

func arr32(b byte) [32]byte {
	var a [32]byte
	for i := range a {
		a[i] = b
	}
	return a
}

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

func ebytes(b byte) []byte { h := arr32(b); return h[:] }

func hx(b byte) string { h := arr32(b); return hex.EncodeToString(h[:]) }

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// fakeChain is an in-memory chainSource.
type fakeChain struct {
	utxos         []koiosutils.UTxO
	mds           map[string]json.RawMessage
	tip           ccli.NodeTip
	params        ccli.ProtocolParams
	tipErr        error
	mdsErr        error
	metadataCalls int
}

func (f *fakeChain) UTxOs(string) ([]koiosutils.UTxO, error) { return f.utxos, nil }
func (f *fakeChain) TxMetadata(txHashes []string) (map[string]json.RawMessage, error) {
	f.metadataCalls++
	res := map[string]json.RawMessage{}
	for _, h := range txHashes {
		if raw, ok := f.mds[h]; ok {
			res[h] = raw
		}
	}
	return res, f.mdsErr
}
func (f *fakeChain) NodeTip(context.Context) (*ccli.NodeTip, error) {
	return &f.tip, f.tipErr
}
func (f *fakeChain) ProtocolParams(context.Context) (*ccli.ProtocolParams, error) {
	return &f.params, nil
}

// testLogger logs through t.Log so failures are visible with -v.
type testSink struct{ t *testing.T }

func (s testSink) Init(logr.RuntimeInfo) {}
func (s testSink) Enabled(int) bool      { return true }
func (s testSink) Info(level int, msg string, kv ...any) {
	s.t.Logf("LOG%d %s %v", level, msg, kv)
}
func (s testSink) Error(err error, msg string, kv ...any) {
	s.t.Logf("ERR %s %v %v", msg, err, kv)
}
func (s testSink) WithValues(kv ...any) logr.LogSink { return s }
func (s testSink) WithName(string) logr.LogSink      { return s }

// testKeys returns a random payer key, its stake key hash and the derived
// payer address.
func testKeys(t *testing.T) (xsk [96]byte, svkh [28]byte, addr string) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	rand.Read(seed)
	copy(xsk[:], ed25519.NewKeyFromSeed(seed))
	rand.Read(xsk[64:])
	rand.Read(svkh[:])
	pkh := common.Blake2b224Hash(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
	var err error
	if addr, err = cardanotx.AddressFromKeyHashes(pkh, svkh, common.AddressNetworkMainnet); err != nil {
		t.Fatal(err)
	}
	return
}

var testParams = ccli.ProtocolParams{MinFeeA: 44, MinFeeB: 155381, CoinsPerUtxoByte: 4310, MaxTxSize: 16384, MaxValSize: 5000}

// Any valid stake address / pool id, the builder only needs their format.
func mustStakeAddress(b []byte) string {
	var h [28]byte
	copy(h[:], b)
	s, err := cardanotx.StakeAddressFromKeyHash(h, common.AddressNetworkMainnet)
	if err != nil {
		panic(err)
	}
	return s
}

var (
	testStakeAddr = mustStakeAddress(ebytes(0x11)) // key hash credential
	testPoolID    = bech32Encode("pool", ebytes(0x22)[:28])
)

func kutxo(hash byte, index uint32, addr string, lovelace uint64) koiosutils.UTxO {
	h := arr32(hash)
	return koiosutils.UTxO{TxHash: hex.EncodeToString(h[:]), TxIndex: index, Address: addr, Lovelace: lovelace}
}

func md(msg string) json.RawMessage { return json.RawMessage(fmt.Sprintf(`{"674":{"msg":[%q]}}`, msg)) }

// newTestPayer returns a payer (not running) on a fake chain holding a
// xyz UTxO, two shared UTxOs and a plain (non F2LB) UTxO.
func newTestPayer(t *testing.T) (*Payer, *fakeChain) {
	t.Helper()
	xsk, svkh, addr := testKeys(t)
	chain := &fakeChain{
		tip:    ccli.NodeTip{Slot: 1_000_000},
		params: testParams,
		utxos: []koiosutils.UTxO{
			kutxo(0x01, 0, addr, 20_000_000), // xyz
			kutxo(0x02, 0, addr, 30_000_000), // shared
			kutxo(0x02, 1, addr, 40_000_000), // shared
			kutxo(0x03, 0, addr, 50_000_000), // no metadata
		},
		mds: map[string]json.RawMessage{
			hx(0x01): md("F2LB: xyz"),
			hx(0x02): md("F2LB:"),
		},
	}
	p := &Payer{
		Logger:    logr.New(testSink{t}),
		ctx:       context.Background(),
		chain:     chain,
		secrets:   &Secrets{XPrvKey: xsk[:], StakeKeyHash: svkh, Address: addr},
		st:        newState(),
		refreshCh: make(chan struct{}),
		txDoneCh:  make(chan txDone),
		dumpCh:    make(chan chan DumpPayerData),
		delegCh:   make(chan delegReqData),
	}
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	return p, chain
}

func (p *Payer) build(t *testing.T, member string) *builtTx {
	t.Helper()
	resCh := make(chan string, 1)
	p.handleDelegation(delegReqData{saddr: testStakeAddr, poolid: testPoolID, member: member, resCh: resCh})
	hexTx := <-resCh
	if hexTx == "" {
		t.Fatalf("build for member %q failed", member)
	}
	tx := &builtTx{Hex: hexTx}
	raw := mustHex(hexTx)
	gt, err := ledger.NewTransactionFromCbor(ledger.TxTypeConway, raw)
	if err != nil {
		t.Fatal(err)
	}
	tx.Hash = hex.EncodeToString(common.Blake2b256(gt.Hash()).Bytes())
	tx.TTLSlot = gt.TTL()
	return tx
}

func (p *Payer) buckets() map[string][]string {
	out := map[string][]string{}
	for k, l := range p.st.buckets {
		for _, u := range l {
			out[k] = append(out[k], u.ID())
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// metadata semantics

func TestBucketKeyFromMessage(t *testing.T) {
	cases := []struct {
		msg  string
		key  string
		want bool
	}{
		{"F2LB: xyz", "xyz", true},
		{"F2LB: XYZ", "xyz", true},
		{"F2LB: xyz more words", "xyz", true},
		{"F2LB:  xyz", "xyz", true},
		{"F2LB:", SharedBucket, true},
		{"F2LB: ", SharedBucket, true},
		{"F2LB:  ", SharedBucket, true},
		{"F2LB::x", SharedBucket, true}, // as before: the first word after the colon is empty
		{"f2lb: xyz", "", false},
		{"", "", false},
		{"something else", "", false},
	}
	for _, c := range cases {
		k, ok := bucketKeyFromMessage(c.msg)
		if k != c.key || ok != c.want {
			t.Errorf("%q: got (%q,%v) want (%q,%v)", c.msg, k, ok, c.key, c.want)
		}
	}
}

func TestValidateMember(t *testing.T) {
	for _, ok := range []string{"xyz", "ABC"} {
		if err := validateMember(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "a b", " a", "a:b", "a:"} {
		if err := validateMember(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestMetadataMessageFromJSON(t *testing.T) {
	if m := metadataMessageFromJSON(md("F2LB: xyz")); m != "F2LB: xyz" {
		t.Fatalf("got %q", m)
	}
	for _, raw := range []string{`{}`, `{"674":{}}`, `{"674":{"msg":[]}}`, `{"1":{"msg":["x"]}}`, `not json`} {
		if m := metadataMessageFromJSON(json.RawMessage(raw)); m != "" {
			t.Errorf("%s: got %q", raw, m)
		}
	}
}

// TestMetadataEndToEnd proves the metadata semantics on the builder side:
// the transaction built for member "xyz" carries {674: {"msg": ["F2LB:
// xyz"]}}, and the same JSON parsing used for the Koios metadata maps it
// back to the "xyz" bucket.
func TestMetadataEndToEnd(t *testing.T) {
	p, _ := newTestPayer(t)
	tx := p.build(t, "xyz")

	raw := mustHex(tx.Hex)
	gt, err := ledger.NewTransactionFromCbor(ledger.TxTypeConway, raw)
	if err != nil {
		t.Fatal(err)
	}
	generic, err := json.Marshal(metadatumToAny(gt.Metadata()))
	if err != nil {
		t.Fatal(err)
	}
	if string(generic) != `{"674":{"msg":["F2LB: xyz"]}}` {
		t.Fatalf("metadata: %s", generic)
	}

	// the generic JSON is what Koios returns for the transaction: it must
	// give the member bucket
	key, ok := bucketKeyFromMetadataJSON(generic)
	if !ok || key != "xyz" {
		t.Fatalf("bucket from metadata: (%q, %v)", key, ok)
	}
	// and the tx hash we bookkeep is the real one
	if h := hex.EncodeToString(common.Blake2b256(gt.Hash()).Bytes()); h != tx.Hash {
		t.Fatalf("hash %s != %s", h, tx.Hash)
	}
	// the transaction is signed by the payer and the TTL is tip + 600
	w := gt.Witnesses().Vkey()
	if len(w) != 2 || w[0].Vkey == nil {
		t.Fatalf("vkey witnesses: %#v", w)
	}
	if !ed25519.Verify(ed25519.PublicKey(w[0].Vkey), gt.Hash().Bytes(), w[0].Signature) {
		t.Fatal("payer witness does not verify")
	}
	if tx.TTLSlot != 1_000_000+txTTLSlots {
		t.Fatalf("ttl %d", tx.TTLSlot)
	}
}

// ---------------------------------------------------------------------------
// hint

func TestParseUTxOHint(t *testing.T) {
	addr := bech32Encode("addr", append([]byte{0x61}, ebytes(0x55)[:28]...)) // enterprise, mainnet
	h := hx(0xab)
	u, err := parseUTxOHint(h + "#3|" + addr + ":1500000")
	if err != nil {
		t.Fatal(err)
	}
	if u.TxHash != arr32(0xab) || u.Index != 3 || u.Address != addr || u.Lovelace != 1500000 {
		t.Fatalf("%+v", u)
	}
	for _, bad := range []string{
		"", h + "#3", h + "#3|" + addr, "zz#3|" + addr + ":1", h + "#x|" + addr + ":1",
		h + "#3|" + addr + ":x", h + "#70000|" + addr + ":1", h + "#" + addr + ":1", h + "#3|notanaddress:1",
	} {
		if _, err := parseUTxOHint(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

// ---------------------------------------------------------------------------
// state machine, without the loop

func TestStateBucketsAndTake(t *testing.T) {
	p, _ := newTestPayer(t)
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	got := p.buckets()
	want := map[string][]string{
		"xyz":        {hx(1) + "#0"},
		SharedBucket: {hx(2) + "#0", hx(2) + "#1"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("buckets: %v want %v", got, want)
	}

	// member utxo first, then shared
	u, bucket, ok := p.st.take("XYZ") // bucket keys are lowercased
	if !ok || bucket != "xyz" || u.TxHash != arr32(1) {
		t.Fatalf("take: (%v, %q, %v)", u, bucket, ok)
	}
	u, bucket, ok = p.st.take("xyz")
	if !ok || bucket != SharedBucket || u.TxHash != arr32(2) || u.Index != 0 {
		t.Fatalf("take shared: (%v, %q, %v)", u, bucket, ok)
	}
	u, _, ok = p.st.take("anybody")
	if !ok || u.Index != 1 {
		t.Fatalf("take shared 2: (%v, %v)", u, ok)
	}
	if _, _, ok := p.st.take("xyz"); ok {
		t.Fatal("take from empty buckets succeeded")
	}

	// a failed refresh leaves the state untouched
	p.chain.(*fakeChain).mdsErr = fmt.Errorf("koios down")
	if err := p.doRefresh(); err == nil {
		t.Fatal("expected error")
	}
	if fmt.Sprint(p.st.buckets) != fmt.Sprint(map[string][]UTxO{"xyz": {}, SharedBucket: {}}) {
		t.Fatalf("buckets after failed refresh: %v", p.st.buckets)
	}
}

func TestStatePendingFlows(t *testing.T) {
	p, _ := newTestPayer(t)
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	before := p.buckets()

	u, bucket, _ := p.st.take("xyz")
	p.st.markPending("aa", u, bucket, 42)
	if len(p.st.buckets["xyz"]) != 0 || !p.st.isPending(u) {
		t.Fatalf("pending not applied: %v", p.st.buckets)
	}
	// while pending, a refresh does not give the utxo back
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	if len(p.st.buckets["xyz"]) != 0 {
		t.Fatalf("pending utxo came back with refresh: %v", p.st.buckets)
	}

	// canceled: back to its bucket (even after a refresh lost the bucket name)
	p.handleTxDone(txDone{hash: "aa", submitted: false})
	if len(p.st.buckets["xyz"]) != 1 || p.st.isPending(u) || len(p.st.pending) != 0 {
		t.Fatalf("canceled: %v %v", p.st.buckets, p.st.pending)
	}

	// submitted: gone
	u, bucket, _ = p.st.take("xyz")
	p.st.markPending("bb", u, bucket, 42)
	p.handleTxDone(txDone{hash: "bb", submitted: true})
	if len(p.st.buckets["xyz"]) != 0 || len(p.st.pending) != 0 {
		t.Fatalf("submitted: %v %v", p.st.buckets, p.st.pending)
	}

	// unknown hash is a no-op
	p.handleTxDone(txDone{hash: "zz", submitted: false})
	if fmt.Sprint(p.buckets()) != fmt.Sprint(map[string][]string{SharedBucket: before[SharedBucket]}) {
		t.Fatalf("unknown tx changed the state: %v", p.st.buckets)
	}
}

func TestStateRefreshWithChangeUtxo(t *testing.T) {
	// after a submission the next refresh shows the change utxo, created
	// by the submitted tx: it carries the member metadata
	p, chain := newTestPayer(t)
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	u, bucket, _ := p.st.take("xyz")
	p.st.markPending("aa", u, bucket, 42)
	p.handleTxDone(txDone{hash: "aa", submitted: true})

	change := hex.EncodeToString(common.Blake2b256Hash([]byte("aa")).Bytes())
	changeUtxo := kutxo(0x00, 0, p.GetAddress(), 19_000_000)
	changeUtxo.TxHash = change
	chain.utxos = append(chain.utxos[1:], changeUtxo)
	chain.mds[change] = md("F2LB: xyz")
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	if b := p.st.buckets["xyz"]; len(b) != 1 || b[0].TxHashHex() != change {
		t.Fatalf("change utxo not in the member bucket: %v", p.st.buckets)
	}
}

// ---------------------------------------------------------------------------
// delegation handling, without the loop

func TestHandleDelegation(t *testing.T) {
	p, chain := newTestPayer(t)
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}

	// bad members fail without consuming any utxo
	for _, member := range []string{"a:b", "two words"} {
		if res := p.BuildDelegationTxSync(testStakeAddr, testPoolID, member, ""); res != "" {
			t.Errorf("member %q: got a tx", member)
		}
	}
	if len(p.st.buckets["xyz"]) != 1 {
		t.Fatalf("utxo consumed by an invalid member: %v", p.st.buckets)
	}

	// build failures give the utxo back
	chain.tipErr = fmt.Errorf("no node")
	if res := p.BuildDelegationTxSync(testStakeAddr, testPoolID, "xyz", ""); res != "" {
		t.Fatal("build without node tip succeeded")
	}
	if len(p.st.buckets["xyz"]) != 1 || len(p.st.pending) != 0 || len(p.st.processing) != 0 {
		t.Fatalf("state after failure: %v %v %v", p.st.buckets, p.st.pending, p.st.processing)
	}
	chain.tipErr = nil

}

func TestHandleDelegationWithHint(t *testing.T) {
	p, _ := newTestPayer(t)
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	hintAddr := bech32Encode("addr", append([]byte{0x61}, ebytes(7)[:28]...))
	hint := hx(0xcd) + "#2|" + hintAddr + ":5000000"

	resCh := make(chan string, 1)
	p.handleDelegation(delegReqData{saddr: testStakeAddr, poolid: testPoolID, member: "xyz", utxoid: hint, resCh: resCh})
	hexTx := <-resCh
	if hexTx == "" {
		t.Fatal("build with hint failed")
	}
	gt, err := ledger.NewTransactionFromCbor(ledger.TxTypeConway, mustHex(hexTx))
	if err != nil {
		t.Fatal(err)
	}
	ins := gt.Inputs()
	if len(ins) != 2 {
		t.Fatalf("inputs: %d", len(ins))
	}
	outs := gt.Outputs()
	if len(outs) != 2 { // hint back + change
		t.Fatalf("outputs: %d", len(outs))
	}
	found := false
	for _, o := range outs {
		if o.Address().String() == hintAddr && o.Amount().Cmp(big.NewInt(5000000)) == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("hint output not found: %+v", outs)
	}
	// three vkey witnesses: payer, member, hint owner
	if w := gt.Witnesses().Vkey(); len(w) != 3 {
		t.Fatalf("vkey witnesses: %d", len(w))
	}
	// an invalid hint is ignored and the build goes on without it
	resCh = make(chan string, 1)
	p.handleDelegation(delegReqData{saddr: testStakeAddr, poolid: testPoolID, member: "xyz", utxoid: "garbage", resCh: resCh})
	if hexTx = <-resCh; hexTx == "" {
		t.Fatal("build with bad hint failed")
	}
	if gt, err = ledger.NewTransactionFromCbor(ledger.TxTypeConway, mustHex(hexTx)); err != nil {
		t.Fatal(err)
	}
	if len(gt.Inputs()) != 1 {
		t.Fatalf("inputs with bad hint: %d", len(gt.Inputs()))
	}
}

// BuildDelegationTxSync serves a delegation request on the caller's
// goroutine, bypassing the loop.
func (p *Payer) BuildDelegationTxSync(saddr, poolid, member, utxoid string) string {
	resCh := make(chan string, 1)
	p.handleDelegation(delegReqData{saddr: saddr, poolid: poolid, member: member, utxoid: utxoid, resCh: resCh})
	return <-resCh
}

// ---------------------------------------------------------------------------
// loop

func TestPayerLoop(t *testing.T) {
	p, _ := newTestPayer(t)
	ctx, cancel := context.WithCancel(context.Background())
	p.ctx = ctx
	done := make(chan error, 1)
	go func() { done <- p.Run() }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("loop did not stop")
		}
	}()

	dump := func() DumpPayerData {
		ch := make(chan DumpPayerData, 1)
		p.DumpInto(ch)
		return <-ch
	}
	if d := dump(); len(d.Utxos) != 3 || len(d.Pending) != 0 {
		t.Fatalf("initial dump: %+v", d)
	}

	// a pending tx is in the dump and its utxo not available any more
	hexTx := p.BuildDelegationTx(testStakeAddr, testPoolID, "xyz", "")
	if hexTx == "" {
		t.Fatal("BuildDelegationTx failed")
	}
	gt, _ := ledger.NewTransactionFromCbor(ledger.TxTypeConway, mustHex(hexTx))
	hash := hex.EncodeToString(common.Blake2b256(gt.Hash()).Bytes())
	if d := dump(); len(d.Pending) != 1 || len(d.Pending[hash]) != 1 || len(d.Utxos) != 2 || d.Utxos[0].TxHash != arr32(2) {
		t.Fatalf("dump with pending: %+v", d)
	}

	// canceled: back, and a refresh is coalesced in a single one
	p.CanceledTx(hash)
	p.Refresh()
	p.Refresh()
	if d := dump(); len(d.Pending) != 0 || len(d.Utxos) != 3 {
		t.Fatalf("dump after cancel: %+v", d)
	}

	// submitted: gone
	p.BuildDelegationTx(testStakeAddr, testPoolID, "xyz", "")
	p.SubmittedTx(hash)
	if d := dump(); len(d.Pending) != 0 || len(d.Utxos) != 2 || len(d.Metadata2Utxo["xyz"]) != 0 {
		t.Fatalf("dump after submit: %+v", d)
	}
	// BuildDelegationTx needs saddr, poolid and member
	if p.BuildDelegationTx("", testPoolID, "xyz", "") != "" || p.BuildDelegationTx(testStakeAddr, testPoolID, "", "") != "" {
		t.Fatal("BuildDelegationTx accepted an empty parameter")
	}
}

// ---------------------------------------------------------------------------
// dump shape

func TestDumpPayerDataJSONShape(t *testing.T) {
	p, _ := newTestPayer(t)
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	p.BuildDelegationTxSync(testStakeAddr, testPoolID, "xyz", "")
	d := p.dump()
	h := p.st.pending
	var pendHash string
	for k := range h {
		pendHash = k
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	addr := p.GetAddress()
	x1 := hx(1)
	x2 := hx(2)
	utxo := func(txh string, idx int, lovelace uint64) string {
		// map keys are sorted by encoding/json, as with the old map[string]any
		return fmt.Sprintf(`{"address":"%s","amount":{"Coin":%d,"MultiAsset":{}},"tx_hash":"%s","tx_index":%d,"utxo":"%s#%d"}`, addr, lovelace, txh, idx, txh, idx)
	}
	want := fmt.Sprintf(`{"metadata2utxo":{"shared":[%s,%s],"xyz":[]},"utxos":[%s,%s],"processing":[],"pending":{"%s":[%s]}}`,
		utxo(x2, 0, 30_000_000), utxo(x2, 1, 40_000_000),
		utxo(x2, 0, 30_000_000), utxo(x2, 1, 40_000_000),
		pendHash, utxo(x1, 0, 20_000_000))
	if string(raw) != want {
		t.Fatalf("dump:\n%s\nwant:\n%s", raw, want)
	}
	// empty maps/slices are not null
	raw, _ = json.Marshal(DumpPayerData{})
	if string(raw) != `{"metadata2utxo":{},"utxos":[],"processing":[],"pending":{}}` {
		t.Fatalf("empty dump: %s", raw)
	}
}

// ---------------------------------------------------------------------------
// secrets

func TestLoadSecrets(t *testing.T) {
	xsk, svkh, addr := testKeys(t)
	dir := t.TempDir()
	plain := fmt.Sprintf(`{"addr_xsk":%q,"stake_vkh":%q}`, bech32Encode("addr_xsk", xsk[:]), bech32Encode("stake_vkh", svkh[:]))

	write := func(content, pass string) string {
		t.Helper()
		path := filepath.Join(dir, fmt.Sprintf("secrets-%d.age", time.Now().UnixNano()))
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		recipient, err := age.NewScryptRecipient(pass)
		if err != nil {
			t.Fatal(err)
		}
		aw := armor.NewWriter(f)
		w, err := age.Encrypt(aw, recipient)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := aw.Close(); err != nil {
			t.Fatal(err)
		}
		f.Close()
		return path
	}

	oldPath, oldPass := secretsFilePath, passphrase
	defer func() { secretsFilePath, passphrase = oldPath, oldPass }()

	good := write(plain, "secret")
	secretsFilePath, passphrase = good, "secret"
	s, err := loadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	if s.Address != addr || s.StakeKeyHash != svkh || string(s.XPrvKey) != string(xsk[:]) {
		t.Fatalf("loaded %s %x", s.Address, s.StakeKeyHash)
	}
	// the loaded key signs a transaction for the loaded address
	p := &Payer{Logger: logr.Discard(), ctx: context.Background(), secrets: s,
		chain: &fakeChain{tip: ccli.NodeTip{Slot: 1}, params: testParams}}
	if _, err := p.buildDelegationTx(context.Background(), testStakeAddr, testPoolID, "xyz",
		UTxO{UTxO: cardanotx.UTxO{TxHash: arr32(1), Address: addr, Lovelace: 20_000_000}}, nil); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, content, pass string
		want                error
	}{
		{"empty passphrase", plain, "", ErrEmptyPassphrase},
		{"wrong passphrase", plain, "other", nil},
		{"not json", "hello", "secret", nil},
		{"missing addr_xsk", `{"stake_vkh":"x"}`, "secret", ErrSecretsFileWrongContent},
		{"missing stake_vkh", `{"addr_xsk":"x"}`, "secret", ErrSecretsFileWrongContent},
		{"bad addr_xsk", `{"addr_xsk":"addr_xsk1q","stake_vkh":"stake_vkh1q"}`, "secret", nil},
	}
	for _, c := range cases {
		secretsFilePath, passphrase = write(c.content, "secret"), c.pass
		_, err := loadSecrets()
		if err == nil || (c.want != nil && err != c.want) {
			t.Errorf("%s: got %v want %v", c.name, err, c.want)
		}
	}
	secretsFilePath = filepath.Join(dir, "missing")
	if _, err := loadSecrets(); err == nil {
		t.Error("missing file accepted")
	}
}

func TestKoiosUTxOToUTxO(t *testing.T) {
	const policy = "279c909f348e533da5808898f87f9a14bb2c3dfbbacccd631d927a3f"
	k := koiosutils.UTxO{
		TxHash: hx(0x11), TxIndex: 2, Address: "addr1x", Lovelace: 7, BlockTime: 5,
		Assets: map[string]map[string]uint64{policy: {"746f6b": 9, "": 1}},
	}
	u, err := koiosUTxOToUTxO(k)
	if err != nil {
		t.Fatal(err)
	}
	if u.TxHash != arr32(0x11) || u.Index != 2 || u.Address != "addr1x" || u.Lovelace != 7 || u.BlockTime != 5 || len(u.Assets) != 2 {
		t.Fatalf("%+v", u)
	}
	if string(u.Assets[0].Name) != "" || u.Assets[0].Quantity != 1 || string(u.Assets[1].Name) != "tok" || u.Assets[1].Quantity != 9 ||
		hex.EncodeToString(u.Assets[1].PolicyID[:]) != policy {
		t.Fatalf("assets: %+v", u.Assets)
	}
	if u.ID() != hx(0x11)+"#2" {
		t.Fatalf("id %s", u.ID())
	}
	for _, bad := range []koiosutils.UTxO{
		{TxHash: "zz", TxIndex: 0}, {TxHash: "abcd", TxIndex: 0}, {TxHash: hx(1), TxIndex: 70000},
		{TxHash: hx(1), TxIndex: 0, Assets: map[string]map[string]uint64{"zz": {"": 1}}},
		{TxHash: hx(1), TxIndex: 0, Assets: map[string]map[string]uint64{policy: {"zz": 1}}},
		{TxHash: hx(1), TxIndex: 0, Assets: map[string]map[string]uint64{policy: {hex.EncodeToString(make([]byte, 33)): 1}}},
	} {
		if _, err := koiosUTxOToUTxO(bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

// TestHandleDelegationWithoutMember checks that a delegation without a member
// name is paid by the shared UTxOs and labelled "F2LB: shared", as the original
// payer did for the pools without a ticker.
func TestHandleDelegationWithoutMember(t *testing.T) {
	p, _ := newTestPayer(t)
	if err := p.doRefresh(); err != nil {
		t.Fatal(err)
	}
	sharedBefore := len(p.st.buckets[SharedBucket])
	xyzBefore := len(p.st.buckets["xyz"])
	if sharedBefore == 0 {
		t.Fatalf("no shared utxo in the test chain: %v", p.st.buckets)
	}

	res := p.BuildDelegationTxSync(testStakeAddr, testPoolID, "", "")
	if res == "" {
		t.Fatal("delegation without member failed")
	}

	if len(p.st.buckets[SharedBucket]) != sharedBefore-1 {
		t.Errorf("shared bucket: %d utxos, want %d", len(p.st.buckets[SharedBucket]), sharedBefore-1)
	}
	if len(p.st.buckets["xyz"]) != xyzBefore {
		t.Errorf("member bucket consumed by a delegation without member: %v", p.st.buckets)
	}

	// the metadata carries the shared label
	raw, err := hex.DecodeString(res)
	if err != nil {
		t.Fatal(err)
	}
	gt, err := ledger.NewTransactionFromCbor(ledger.TxTypeConway, raw)
	if err != nil {
		t.Fatal(err)
	}
	js, _ := json.Marshal(metadatumToAny(gt.Metadata()))
	if want := `{"674":{"msg":["F2LB: shared"]}}`; string(js) != want {
		t.Errorf("metadata: got %s, want %s", js, want)
	}
}
