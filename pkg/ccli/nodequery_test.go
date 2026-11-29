package ccli

import (
	"encoding/hex"
	"testing"
)

// Golden values recorded live from the node's chain-dep-state at epoch 670
// (2026-11-30, socket bart.bardels.me_33333.sock), cross-checked against
// cardano-cli 11.0.0 `query protocol-state` and the Koios epoch_params
// nonces (epoch 670: 9e433260..., epoch 669: 431140b8...).
const (
	goldenCandidateNonce      = "67facbc693b029f8327c6d7fefcd0a3411092a7f77d3b3e6e5638a35f71f8473"
	goldenLastEpochBlockNonce = "a991fb28ca6531109f4d34c9b38c6740fa28c35d3aca67ee301fa425db88ebd3"
	goldenEvolvingNonce       = "5be9c5905386319650454ebf8c279102a9a548be7569ab1bb4a5713227fa9a7d"
	goldenEpochNonce          = "9e4332603ffb241e312cc70cbaaa07a89dc64d1e9a5fe460c86213940338fb2b"
	goldenPreviousEpochNonce  = "431140b8d54886974b4dc74eae783091b2c2a1ce2b10bce36b15b39a0e8d0abf"
	goldenLabNonce            = "db253f5b2659b0d9aeac6048e6ed06709f6d9db1191830a3cd46f6f9c2ff7f4b"
	// blake2b_256(candidateNonce || lastEpochBlockNonce), computed
	// independently (python hashlib.blake2b).
	goldenNextEpochNonce        = "2834cc215744c705202c6cd6626d14f9cdb2c9f2c565c2c1d39b3a4be59f50f0"
	goldenNextEpochNonceNeutral = "3760abbf6f43348c167abb2692e0a3dd1affd6bf36b2272d956106db03198685"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex constant %q: %v", s, err)
	}
	return b
}

// nonce mimics the gouroboros v0.135.x cbor decode of the Haskell Nonce
// sum-type: [1, <32 bytes>] when set, [0] when neutral.
func nonce(set bool, s string) []any {
	if !set {
		return []any{uint64(nonceTagNone)}
	}
	return []any{uint64(nonceTagSet), mustHex2(s)}
}

func mustHex2(s string) []byte {
	b, _ := hex.DecodeString(s)
	return b
}

// liveChainDepState builds the untyped DebugChainDepState result exactly as
// decoded against the live node (Praos layout, version 0, 8 fields).
func liveChainDepState() []any {
	state := []any{
		[]any{uint64(1), uint64(204396854)}, // lastSlot (WithOrigin At)
		map[any]any{},                       // opCertCounters (empty for the test)
		nonce(true, goldenEvolvingNonce),
		nonce(true, goldenCandidateNonce),
		nonce(true, goldenEpochNonce),
		nonce(true, goldenPreviousEpochNonce),
		nonce(true, goldenLabNonce),
		nonce(true, goldenLastEpochBlockNonce),
	}
	return []any{[]any{uint64(chainDepStateVersionPraos), state}}
}

func TestDecodeChainDepStateNonces(t *testing.T) {
	candidate, lebn, err := decodeChainDepStateNonces(liveChainDepState())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if hex.EncodeToString(candidate) != goldenCandidateNonce {
		t.Errorf("candidate nonce = %s, want %s", hex.EncodeToString(candidate), goldenCandidateNonce)
	}
	if hex.EncodeToString(lebn) != goldenLastEpochBlockNonce {
		t.Errorf("last epoch block nonce = %s, want %s", hex.EncodeToString(lebn), goldenLastEpochBlockNonce)
	}
}

func TestNextEpochNonce(t *testing.T) {
	got, err := nextEpochNonce(mustHex(t, goldenCandidateNonce), mustHex(t, goldenLastEpochBlockNonce))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != goldenNextEpochNonce {
		t.Errorf("next epoch nonce = %s, want %s", got, goldenNextEpochNonce)
	}

	// neutral last epoch block nonce: identity, hash of the candidate alone
	got, err = nextEpochNonce(mustHex(t, goldenCandidateNonce), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != goldenNextEpochNonceNeutral {
		t.Errorf("next epoch nonce (neutral lebn) = %s, want %s", got, goldenNextEpochNonceNeutral)
	}
}

func TestNextEpochNonceErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		cand int
		lebn int
	}{{
		name: "short candidate",
		cand: 31,
		lebn: 32,
	}, {
		name: "long candidate",
		cand: 33,
		lebn: 32,
	}, {
		name: "odd length last epoch block nonce",
		cand: 32,
		lebn: 16,
	}} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := nextEpochNonce(make([]byte, tt.cand), make([]byte, tt.lebn)); err == nil {
				t.Errorf("expected an error")
			}
		})
	}
}

func TestDecodeChainDepStateNoncesErrors(t *testing.T) {
	build := func(f func(l []any) any) any { return f(liveChainDepState()) }
	tests := []struct {
		name   string
		result any
	}{
		{"neutral candidate nonce", build(func(l []any) any {
			l[0].([]any)[1].([]any)[3] = nonce(false, "")
			return l
		})},
		{"unsupported version", build(func(l []any) any {
			l[0].([]any)[0] = uint64(1)
			return l
		})},
		{"wrong field count", build(func(l []any) any {
			pair := l[0].([]any)
			state := pair[1].([]any)
			pair[1] = state[:len(state)-1]
			return l
		})},
		{"bad nonce tag", build(func(l []any) any {
			l[0].([]any)[1].([]any)[7] = []any{uint64(5), mustHex2(goldenLastEpochBlockNonce)}
			return l
		})},
		{"short nonce bytes", build(func(l []any) any {
			l[0].([]any)[1].([]any)[3] = []any{uint64(1), make([]byte, 31)}
			return l
		})},
		{"empty result", []any{}},
		{"wrong outer type", "not-a-list"},
		{"missing version pair", []any{[]any{uint64(0)}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := decodeChainDepStateNonces(tt.result); err == nil {
				t.Errorf("expected an error")
			}
		})
	}
}

func TestDecodeNonceNeutral(t *testing.T) {
	b, set, err := decodeNonce(nonce(false, ""))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if set || b != nil {
		t.Errorf("decodeNonce(neutral) = (%v, %v), want (nil, false)", b, set)
	}
}
