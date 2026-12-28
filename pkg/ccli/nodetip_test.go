package ccli

import "testing"

// Sample output of `cardano-cli query tip --mainnet` (fields other than
// block/epoch/slot must be ignored by parseNodeTip).
const tipJson = `{
  "block": 10430233,
  "epoch": 504,
  "hash": "f6d6b1a5a68b0d7b4b0c4b0d2c1c0d5b4a2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e",
  "slot": 121234567,
  "syncProgress": "100.00"
}`

func TestParseNodeTip(t *testing.T) {
	tip, err := parseNodeTip(tipJson)
	if err != nil {
		t.Fatalf("parseNodeTip failed: %v", err)
	}
	if tip.Block != 10430233 {
		t.Errorf("Block = %d, want %d", tip.Block, 10430233)
	}
	if tip.Epoch != 504 {
		t.Errorf("Epoch = %d, want %d", tip.Epoch, 504)
	}
	if tip.Slot != 121234567 {
		t.Errorf("Slot = %d, want %d", tip.Slot, 121234567)
	}
}

func TestParseNodeTipMinimal(t *testing.T) {
	tip, err := parseNodeTip(`{"epoch": 1, "slot": 2, "block": 3}`)
	if err != nil {
		t.Fatalf("parseNodeTip failed: %v", err)
	}
	if tip.Epoch != 1 || tip.Slot != 2 || tip.Block != 3 {
		t.Errorf("got %+v, want {Epoch:1 Slot:2 Block:3}", tip)
	}
}

func TestParseNodeTipInvalidJson(t *testing.T) {
	if _, err := parseNodeTip("not json"); err == nil {
		t.Error("expected error for invalid JSON, got nil")
	}
}
