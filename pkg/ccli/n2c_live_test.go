package ccli

import (
	"context"
	"encoding/hex"
	"os"
	"testing"
	"time"
)

// Live tests against a real cardano-node socket. Skipped unless
// F2LB_LIVE_SOCKET points to a node-to-client socket (mainnet):
//
//	F2LB_LIVE_SOCKET=$HOME/.local/share/cardano-socket-over-tcp/<host>_33333.sock \
//	  go test ./pkg/ccli/ -run Live -v
func liveSocket(t *testing.T) string {
	t.Helper()
	sp := os.Getenv("F2LB_LIVE_SOCKET")
	if sp == "" {
		t.Skip("F2LB_LIVE_SOCKET not set: skipping live node test")
	}
	if !availableAsSocket(sp) {
		t.Skipf("%s is not a socket: skipping live node test", sp)
	}
	return sp
}

func TestLiveGetNodeTip(t *testing.T) {
	sp := liveSocket(t)
	socketPath, fallbackSocketPath = sp, ""
	t.Cleanup(func() { socketPath, fallbackSocketPath = "", "" })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tip, err := queryNodeTip(ctx)
	if err != nil {
		t.Fatalf("queryNodeTip: %v", err)
	}
	t.Logf("tip: block=%d epoch=%d slot=%d hash=%s", tip.Block, tip.Epoch, tip.Slot, tip.Hash)

	if tip.Block == 0 || tip.Epoch < 600 || tip.Slot == 0 {
		t.Errorf("implausible tip %+v", tip)
	}
	hash, err := hex.DecodeString(tip.Hash)
	if err != nil || len(hash) != 32 {
		t.Errorf("hash %q is not 32 hex-encoded bytes", tip.Hash)
	}

	// The same through the public API (and its JSON shape).
	pub, err := GetNodeTip(ctx)
	if err != nil {
		t.Fatalf("GetNodeTip: %v", err)
	}
	if pub.Epoch != tip.Epoch {
		t.Errorf("epoch changed between two consecutive queries: %d vs %d", pub.Epoch, tip.Epoch)
	}
	if pub.Block < tip.Block || pub.Slot < tip.Slot {
		t.Errorf("tip went backwards: %+v then %+v", tip, pub)
	}
	if pub.Block-tip.Block > 100 {
		t.Errorf("unexpected tip jump: %+v then %+v", tip, pub)
	}
}

func TestLiveGetProtocolParams(t *testing.T) {
	sp := liveSocket(t)
	socketPath, fallbackSocketPath = sp, ""
	t.Cleanup(func() { socketPath, fallbackSocketPath = "", "" })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pp, err := GetProtocolParams(ctx)
	if err != nil {
		t.Fatalf("GetProtocolParams: %v", err)
	}
	t.Logf("params: %+v", pp)

	// Mainnet values since the Conway hard fork (epoch 507), unless
	// governance changed them since: update when that happens.
	if pp.MinFeeA != 44 {
		t.Errorf("MinFeeA = %d, want 44", pp.MinFeeA)
	}
	if pp.MinFeeB != 155381 {
		t.Errorf("MinFeeB = %d, want 155381", pp.MinFeeB)
	}
	if pp.CoinsPerUtxoByte != 4310 {
		t.Errorf("CoinsPerUtxoByte = %d, want 4310", pp.CoinsPerUtxoByte)
	}
	if pp.MaxTxSize != 16384 {
		t.Errorf("MaxTxSize = %d, want 16384", pp.MaxTxSize)
	}
	if pp.MaxValSize != 5000 {
		t.Errorf("MaxValSize = %d, want 5000", pp.MaxValSize)
	}
	if pp.KeyDeposit != 2000000 {
		t.Errorf("KeyDeposit = %d, want 2000000", pp.KeyDeposit)
	}
	if pp.PoolDeposit != 500000000 {
		t.Errorf("PoolDeposit = %d, want 500000000", pp.PoolDeposit)
	}
	if fee := pp.MinFee(1000); fee != 44*1000+155381 {
		t.Errorf("MinFee(1000) = %d, want %d", fee, 44*1000+155381)
	}
}
