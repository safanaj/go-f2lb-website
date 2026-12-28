package txbuilder

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/blinklabs-io/gouroboros/ledger/common"
)

// SharedBucket is the bucket of the UTxOs whose creating transaction has
// an F2LB metadata without a member name: they can pay for anybody.
const SharedBucket = "shared"

// metadataMessageFromJSON extracts the delegation message from the raw
// JSON metadata of a transaction, as returned by Koios: the value is
// metadata[<label>]["msg"][0]. It returns "" when the metadata has no such
// entry.
func metadataMessageFromJSON(raw []byte) string {
	var md struct {
		Label struct {
			Msg []string `json:"msg"`
		} `json:"674"`
	}
	if err := json.Unmarshal(raw, &md); err != nil {
		return ""
	}
	if len(md.Label.Msg) == 0 {
		return ""
	}
	return md.Label.Msg[0]
}

// metadatumToAny converts a decoded transaction metadatum into generic Go
// values (map[string]any, []any, *big.Int, string, []byte), so it can be
// marshaled to JSON and compared with what Koios returns.
func metadatumToAny(md common.TransactionMetadatum) any {
	switch v := md.(type) {
	case common.MetaMap:
		m := map[string]any{}
		for _, p := range v.Pairs {
			m[fmt.Sprint(metadatumToAny(p.Key))] = metadatumToAny(p.Value)
		}
		return m
	case common.MetaList:
		l := make([]any, 0, len(v.Items))
		for _, i := range v.Items {
			l = append(l, metadatumToAny(i))
		}
		return l
	case common.MetaInt:
		return v.Value
	case common.MetaText:
		return v.Value
	case common.MetaBytes:
		return v.Value
	}
	return nil
}

// bucketKeyFromMessage returns the bucket key of a transaction given its
// 674 metadata message, and whether the transaction is a "delegation
// change" of the payer at all (message prefixed with "F2LB:").
//
// The key is the lowercased first non empty word after the colon
// ("F2LB: xyz ..." -> "xyz"), or SharedBucket when there is none.
func bucketKeyFromMessage(msg string) (string, bool) {
	if !strings.HasPrefix(msg, "F2LB:") {
		return "", false
	}
	parts := strings.Split(msg, ":")
	if len(parts) > 1 {
		for _, w := range strings.Split(parts[1], " ") {
			if w != "" {
				return strings.ToLower(w), true
			}
		}
	}
	return SharedBucket, true
}

// bucketKeyFromMetadataJSON is the full path from the raw metadata of a
// transaction to its bucket key: false when the transaction is not a
// delegation change of the payer.
func bucketKeyFromMetadataJSON(raw []byte) (string, bool) {
	return bucketKeyFromMessage(metadataMessageFromJSON(raw))
}

// validateMember checks the member name that becomes the metadata message
// after the "F2LB: " prefix: a single word, not empty, without colons
// (a colon would make the word be skipped as prefix of the bucket key).
func validateMember(member string) error {
	if member == "" {
		return fmt.Errorf("empty member")
	}
	if strings.ContainsAny(member, ":") || len(strings.Fields(member)) != 1 || member != strings.TrimSpace(member) {
		return fmt.Errorf("member %q must be a single word without colons", member)
	}
	return nil
}
