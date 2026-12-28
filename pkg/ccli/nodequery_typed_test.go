package ccli

import (
	"encoding/hex"
	"testing"

	"github.com/blinklabs-io/gouroboros/cbor"
	"github.com/blinklabs-io/gouroboros/protocol/localstatequery"
)

// decodeReply decodes a wire reply exactly like the library's
// runWrappedQuery on the live path: the node answers a QueryIfCurrent with
// a one-element array, whose element is the [version, state] pair decoded
// into the typed result.
func decodeReply(t *testing.T, stateCbor []byte) localstatequery.DebugChainDepStateResult {
	t.Helper()
	var reply []localstatequery.DebugChainDepStateResult
	if _, err := cbor.Decode(stateCbor, &reply); err != nil {
		t.Fatalf("decoding chain-dep-state reply: %v", err)
	}
	if len(reply) != 1 {
		t.Fatalf("reply has %d elements, want 1", len(reply))
	}
	return reply[0]
}

// The golden values of nodequery_test.go, pushed through the typed
// gouroboros (>= v0.219.0) DebugChainDepStateResult: the same Praos
// chain-dep-state is encoded to CBOR, decoded like DebugChainDepState does
// on the live path and the nonces are read with noncesFromChainDepState.
func TestTypedChainDepStateNonces(t *testing.T) {
	stateCbor, err := cbor.Encode(liveChainDepState())
	if err != nil {
		t.Fatalf("encoding golden chain-dep-state: %v", err)
	}
	cds := decodeReply(t, stateCbor)
	if cds.Protocol != localstatequery.ChainDepStateProtocolPraos {
		t.Fatalf("protocol = %d, want Praos", cds.Protocol)
	}

	candidate, lebn, err := noncesFromChainDepState(&cds)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if hex.EncodeToString(candidate) != goldenCandidateNonce {
		t.Errorf("candidate nonce = %s, want %s", hex.EncodeToString(candidate), goldenCandidateNonce)
	}
	if hex.EncodeToString(lebn) != goldenLastEpochBlockNonce {
		t.Errorf("last epoch block nonce = %s, want %s", hex.EncodeToString(lebn), goldenLastEpochBlockNonce)
	}

	next, err := nextEpochNonce(candidate, lebn)
	if err != nil {
		t.Fatalf("nextEpochNonce: %v", err)
	}
	if next != goldenNextEpochNonce {
		t.Errorf("next epoch nonce = %s, want %s", next, goldenNextEpochNonce)
	}

	// the other nonces of the golden state, field by field
	want := map[string]string{
		"evolving":  goldenEvolvingNonce,
		"epoch":     goldenEpochNonce,
		"previous":  goldenPreviousEpochNonce,
		"lab":       goldenLabNonce,
		"lastBlock": goldenLastEpochBlockNonce,
	}
	got := map[string][32]byte{
		"evolving":  cds.EvolvingNonce.Value,
		"epoch":     cds.EpochNonce.Value,
		"previous":  cds.PreviousEpochNonce.Value,
		"lab":       cds.LabNonce.Value,
		"lastBlock": cds.LastEpochBlockNonce.Value,
	}
	for name, w := range want {
		v := got[name]
		if g := hex.EncodeToString(v[:]); g != w {
			t.Errorf("%s nonce = %s, want %s", name, g, w)
		}
	}
}

// A neutral candidate nonce is not computable, a neutral last-epoch-block
// nonce blends in nothing (same as the untyped decoder and the golden
// TestNextEpochNonce neutral case).
func TestTypedChainDepStateNeutralNonces(t *testing.T) {
	state := liveChainDepState()
	fields := state[0].([]any)[1].([]any)
	fields[3] = nonce(false, "") // candidate
	fields[7] = nonce(false, "") // last epoch block nonce
	stateCbor, err := cbor.Encode(state)
	if err != nil {
		t.Fatalf("encoding: %v", err)
	}
	if _, _, err := noncesFromChainDepState(decodeReplyPtr(t, stateCbor)); err == nil {
		t.Errorf("neutral candidate nonce: want an error")
	}

	fields[3] = nonce(true, goldenCandidateNonce)
	stateCbor, err = cbor.Encode(state)
	if err != nil {
		t.Fatalf("encoding: %v", err)
	}
	candidate, lebn, err := noncesFromChainDepState(decodeReplyPtr(t, stateCbor))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	next, err := nextEpochNonce(candidate, lebn)
	if err != nil {
		t.Fatalf("nextEpochNonce: %v", err)
	}
	if next != goldenNextEpochNonceNeutral {
		t.Errorf("next epoch nonce = %s, want %s", next, goldenNextEpochNonceNeutral)
	}
}

func decodeReplyPtr(t *testing.T, stateCbor []byte) *localstatequery.DebugChainDepStateResult {
	cds := decodeReply(t, stateCbor)
	return &cds
}
