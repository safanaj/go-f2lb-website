package ccli

import (
	"testing"

	"github.com/blinklabs-io/gouroboros/ledger/conway"
	"github.com/blinklabs-io/gouroboros/ledger/dijkstra"
)

func TestProtocolParamsFromQuery(t *testing.T) {
	src := &conway.ConwayProtocolParameters{
		MinFeeA: 44, MinFeeB: 155381, MaxTxSize: 16384, MaxValueSize: 5000,
		KeyDeposit: 2_000_000, PoolDeposit: 500_000_000, AdaPerUtxoByte: 4310,
	}
	for _, tc := range []struct {
		name string
		in   any
	}{
		{"conway", src},
		{"dijkstra", &dijkstra.DijkstraProtocolParameters{ConwayProtocolParameters: *src}},
	} {
		pp, err := protocolParamsFromQuery(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		want := ProtocolParams{44, 155381, 4310, 16384, 5000, 2_000_000, 500_000_000}
		if pp == nil || *pp != want {
			t.Errorf("%s: got %+v, want %+v", tc.name, pp, want)
		}
	}
	if _, err := protocolParamsFromQuery(map[string]any{}); err == nil {
		t.Error("unsupported type: expected an error")
	}
}

func TestProtocolParamsMinFee(t *testing.T) {
	pp := &ProtocolParams{MinFeeA: 44, MinFeeB: 155381}
	if got := pp.MinFee(300); got != 168581 {
		t.Errorf("MinFee(300) = %d, want 168581", got)
	}
}
