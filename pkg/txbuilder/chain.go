package txbuilder

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cardano-community/koios-go-client/v4"
	"github.com/safanaj/go-f2lb/pkg/caches/koiosutils"
	"github.com/safanaj/go-f2lb/pkg/cardanotx"
	"github.com/safanaj/go-f2lb/pkg/ccli"
)

// chainSource is the chain access of the payer: the UTxOs of an address,
// the raw metadata (label 674) of the transactions that created them, the
// node tip and
// the protocol parameters. The production implementation is prodChain,
// tests substitute in-memory fakes.
type chainSource interface {
	// UTxOs returns the current UTxOs of the address.
	UTxOs(address string) ([]koiosutils.UTxO, error)
	// TxMetadata returns, for each of the given tx hashes (hex), the raw
	// JSON metadata of the transaction. Hashes without metadata are
	// missing from the map.
	TxMetadata(txHashes []string) (map[string]json.RawMessage, error)
	// NodeTip returns the current tip of the node.
	NodeTip(ctx context.Context) (*ccli.NodeTip, error)
	// ProtocolParams returns the current protocol parameters.
	ProtocolParams(ctx context.Context) (*ccli.ProtocolParams, error)
}

// prodChain is the production chainSource: Koios for UTxOs and metadata,
// the local node (node-to-client, cardano-cli fallback) for tip and
// protocol parameters.
type prodChain struct {
	kc *koiosutils.KoiosClient
}

// newProdChain returns the production chain source.
func newProdChain(ctx context.Context) *prodChain {
	return &prodChain{kc: koiosutils.New(ctx)}
}

func (c *prodChain) UTxOs(address string) ([]koiosutils.UTxO, error) {
	return c.kc.GetUTxOs(address)
}

func (c *prodChain) NodeTip(ctx context.Context) (*ccli.NodeTip, error) {
	return ccli.GetNodeTip(ctx)
}

func (c *prodChain) ProtocolParams(ctx context.Context) (*ccli.ProtocolParams, error) {
	return ccli.GetProtocolParams(ctx)
}

// TxMetadata fetches the /tx_metadata endpoint of Koios, paging over the
// response, and returns the raw metadata keyed by tx hash.
func (c *prodChain) TxMetadata(txHashes []string) (map[string]json.RawMessage, error) {
	if len(txHashes) == 0 {
		return nil, nil
	}
	txhs := make([]koios.TxHash, 0, len(txHashes))
	for _, h := range txHashes {
		txhs = append(txhs, koios.TxHash(h))
	}
	res := make(map[string]json.RawMessage)
	page := uint(1)
	opts := c.kc.GetKoiosClient().NewRequestOptions()
	for {
		o := opts.Clone()
		o.SetCurrentPage(page)
		page++
		mds, err := c.kc.GetKoiosClient().GetTxMetadata(c.kc.GetContext(), txhs, o)
		if err != nil {
			return res, err
		}
		if len(mds.Data) == 0 {
			break
		}
		for _, md := range mds.Data {
			if md.TxHash == "" {
				continue
			}
			if raw, ok := md.Metadata[fmt.Sprint(cardanotx.MetadataLabel)]; ok {
				res[strings.ToLower(string(md.TxHash))] = raw
			}
		}
		if koiosutils.IsResponseComplete(mds.Response) {
			break
		}
	}
	return res, nil
}
