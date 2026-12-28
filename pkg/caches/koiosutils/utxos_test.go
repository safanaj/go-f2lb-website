package koiosutils

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

// Live Koios test. Skipped unless F2LB_LIVE_KOIOS_ADDRESS holds a mainnet
// address (bech32) to query.
func TestGetUTxOs(t *testing.T) {
	addr := os.Getenv("F2LB_LIVE_KOIOS_ADDRESS")
	if addr == "" {
		t.Skip("F2LB_LIVE_KOIOS_ADDRESS not set: skipping live koios test")
	}
	kc := New(context.Background())
	utxos, err := kc.GetUTxOs(addr)
	if err != nil {
		t.Fatalf("GetUTxOs: %v", err)
	}
	var total uint64
	for _, u := range utxos {
		if len(u.TxHash) != 64 || u.Address == "" || u.Lovelace == 0 {
			t.Errorf("malformed utxo %+v", u)
		}
		total += u.Lovelace
	}
	b, _ := json.Marshal(utxos)
	t.Logf("%d utxos, %d lovelace total: %s", len(utxos), total, b)
}
