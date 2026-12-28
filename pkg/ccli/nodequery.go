package ccli

// Library-based node queries (gouroboros local-state-query over the
// node-to-client socket), replacing the cardano-cli executable for
// /api/v0/nonce.next.
//
// The old implementation shelled out to `cardano-cli query protocol-state
// --mainnet` and JSON-parsed its output. The CLI's output format has drifted
// across versions (recent releases encode nonces as plain hex instead of
// {"tag":"Nonce","contents":...} objects, and the deployed CLI currently
// emits trailing content that breaks the JSON decode entirely), which took
// the endpoint down. The node-to-client protocol, in contrast, is stable.
//
// The next-epoch nonce (eta0) is computed exactly as the previous
// implementation did, which matches cncli (pallas-crypto/src/nonce.rs
// generate_epoch_nonce with neutral extra entropy, as on mainnet since the
// Alonzo hard fork):
//
//	next = blake2b_256(candidateNonce || lastEpochBlockNonce)
//
// Both nonces come from the node's chain-dep-state via
// localstatequery.DebugChainDepState(). The decoded layout was validated
// live (epoch 670) against cardano-cli `query protocol-state` and against
// the Koios epoch nonces: field 4 (epochNonce) and field 5
// (previousEpochNonce) matched the published epoch 670 / 669 nonces.
//
// This file reuses the socket configuration managed by this package
// (--cardano-node-socket-path, --fallback-cardano-node-socket-path, the
// CARDANO_NODE_SOCKET_PATH environment variable): a single socket serves
// both the remaining cardano-cli calls and these N2C queries.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	ouroboros "github.com/blinklabs-io/gouroboros"
	lcommon "github.com/blinklabs-io/gouroboros/ledger/common"
	"github.com/blinklabs-io/gouroboros/protocol/localstatequery"
	"golang.org/x/crypto/blake2b"
)

const (
	// nodeQueryDialTimeout bounds dialing the node-to-client socket.
	nodeQueryDialTimeout = 5 * time.Second
	// nodeQueryTimeout bounds the whole query (acquire + chain-dep-state);
	// it unblocks pending queries by tearing the connection down, the same
	// way the previous exec.CommandContext killed the cardano-cli process.
	nodeQueryTimeout = 30 * time.Second

	// chainDepStateVersionPraos is the serialisation version of the Praos
	// chain-dep-state (Babbage era and later, i.e. mainnet today). The
	// TPraos layout (version 1, Shelley..Alonzo) is rejected: this tool
	// only targets mainnet's current eras.
	chainDepStateVersionPraos = 0
	// chainDepStatePraosFields is the field count of the Praos
	// chain-dep-state:
	//  [lastSlot, opCertCounters, evolvingNonce, candidateNonce,
	//   epochNonce, previousEpochNonce, labNonce, lastEpochBlockNonce]
	chainDepStatePraosFields = 8
	// nonce sizes: the Haskell Nonce sum-type, [1, 32 bytes] when set and
	// [0] when neutral.
	nonceSize    = 32
	nonceTagSet  = 1
	nonceTagNone = 0
)

// GetNextEpochNonce queries the configured cardano-node socket(s) with the
// gouroboros local-state-query protocol and returns the hex-encoded nonce
// (eta0) of the upcoming epoch. It replaces the cardano-cli
// `query protocol-state` invocation used before.
//
// Every configured socket is tried in order (primary flag, fallback flag,
// environment) until one answers; failures are joined into the returned
// error so the endpoint can report them.
func GetNextEpochNonce(ctx context.Context) (string, error) {
	sockets := socketCandidates()
	if len(sockets) == 0 {
		return "", fmt.Errorf(
			"no usable cardano-node socket: configure --cardano-node-socket-path, " +
				"--fallback-cardano-node-socket-path or CARDANO_NODE_SOCKET_PATH")
	}
	var errs []error
	for _, sp := range sockets {
		nonce, err := queryNextEpochNonce(ctx, sp)
		if err == nil {
			return nonce, nil
		}
		errs = append(errs, fmt.Errorf("socket %s: %w", sp, err))
	}
	return "", errors.Join(errs...)
}

// socketCandidates returns the usable node socket paths in priority order:
// the --cardano-node-socket-path flag, the --fallback-cardano-node-socket-path
// flag, then the CARDANO_NODE_SOCKET_PATH environment variable. Duplicates
// and non-existent paths are dropped.
func socketCandidates() []string {
	configured := []string{
		socketPath,
		fallbackSocketPath,
		os.Getenv("CARDANO_NODE_SOCKET_PATH"),
	}
	seen := make(map[string]bool, len(configured))
	usable := make([]string, 0, len(configured))
	for _, sp := range configured {
		if sp == "" || seen[sp] || !availableAsSocket(sp) {
			continue
		}
		seen[sp] = true
		usable = append(usable, sp)
	}
	return usable
}

// queryNextEpochNonce performs the query against a single socket.
func queryNextEpochNonce(pctx context.Context, socketPath string) (string, error) {
	ctx, cancel := context.WithTimeout(pctx, nodeQueryTimeout)
	defer cancel()

	conn, err := (&net.Dialer{Timeout: nodeQueryDialTimeout}).DialContext(ctx, "unix", socketPath)
	if err != nil {
		return "", fmt.Errorf("dial: %w", err)
	}
	o, err := ouroboros.NewConnection(
		ouroboros.WithConnection(conn),
		ouroboros.WithNetwork(ouroboros.NetworkMainnet),
		ouroboros.WithLocalStateQueryConfig(localstatequery.NewConfig()),
	)
	if err != nil {
		_ = conn.Close()
		return "", fmt.Errorf("ouroboros connection: %w", err)
	}
	defer func() { _ = o.Close() }()

	// The local-state-query client blocks on its result channel; closing
	// the connection (deferred above and on timeout below) shuts the
	// protocol down and unblocks it, so the goroutine cannot leak.
	type queryResult struct {
		nonce string
		err   error
	}
	done := make(chan queryResult, 1)
	go func() {
		var res queryResult
		lsq := o.LocalStateQuery()
		if lsq == nil || lsq.Client == nil {
			res.err = fmt.Errorf("local-state-query client unavailable")
		} else if err := lsq.Client.AcquireVolatileTip(); err != nil {
			res.err = fmt.Errorf("AcquireVolatileTip: %w", err)
		} else {
			defer func() { _ = lsq.Client.Release() }()
			cds, err := lsq.Client.DebugChainDepState()
			if err != nil {
				res.err = fmt.Errorf("DebugChainDepState: %w", err)
			} else {
				candidate, lastEpochBlockNonce, err := noncesFromChainDepState(cds)
				if err != nil {
					res.err = err
				} else {
					res.nonce, res.err = nextEpochNonce(candidate, lastEpochBlockNonce)
				}
			}
		}
		done <- res
	}()

	select {
	case res := <-done:
		return res.nonce, res.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// noncesFromChainDepState extracts the candidate and last-epoch-block
// nonces from the typed localstatequery.DebugChainDepState result of
// gouroboros (>= v0.219.0 decodes the chain-dep-state itself). The wire
// layout and the Praos (version 0, 8 fields) check are the ones described
// below, now enforced by the library's UnmarshalCBOR.
func noncesFromChainDepState(cds *localstatequery.DebugChainDepStateResult) (candidate []byte, lastEpochBlockNonce []byte, err error) {
	if cds == nil {
		return nil, nil, fmt.Errorf("unexpected chain-dep-state: nil result")
	}
	if cds.Protocol != localstatequery.ChainDepStateProtocolPraos {
		return nil, nil, fmt.Errorf("unsupported chain-dep-state protocol %d (want %d/Praos); pre-Babbage TPraos state is not supported",
			cds.Protocol, localstatequery.ChainDepStateProtocolPraos)
	}
	if cds.CandidateNonce.Type != lcommon.NonceTypeNonce {
		return nil, nil, fmt.Errorf("candidate nonce is still neutral: the next epoch nonce is not computable")
	}
	// A neutral lastEpochBlockNonce is the identity element of the nonce
	// blend (it only occurs in the earliest epochs); it contributes no
	// bytes, which nextEpochNonce handles as a nil value.
	if cds.LastEpochBlockNonce == nil || cds.LastEpochBlockNonce.Type != lcommon.NonceTypeNonce {
		return cds.CandidateNonce.Value[:], nil, nil
	}
	return cds.CandidateNonce.Value[:], cds.LastEpochBlockNonce.Value[:], nil
}

// decodeChainDepStateNonces extracts the candidate and last-epoch-block
// nonces from the untyped localstatequery.DebugChainDepState result of
// gouroboros v0.135.x (which decoded it as `any`).
//
// Deprecated: no longer used on the live path since the upgrade to
// gouroboros v0.219.0 (see noncesFromChainDepState); it is kept, together
// with its golden tests, as the reference decoding of the same layout.
//
// The decoded value is the versioned Praos chain-dep-state:
//
//	[[0, [lastSlot, opCertCounters, evolvingNonce, candidateNonce,
//	      epochNonce, previousEpochNonce, labNonce, lastEpochBlockNonce]]]
//
// where every nonce is the Haskell Nonce sum-type: [1, 32 bytes] when set,
// [0] when neutral.
func decodeChainDepStateNonces(result any) (candidate []byte, lastEpochBlockNonce []byte, err error) {
	bad := func(format string, args ...any) ([]byte, []byte, error) {
		return nil, nil, fmt.Errorf("unexpected chain-dep-state: "+format, args...)
	}
	wrap, ok := result.([]any)
	if !ok || len(wrap) != 1 {
		return bad("result %T, want 1-element list", result)
	}
	pair, ok := wrap[0].([]any)
	if !ok || len(pair) != 2 {
		return bad("versioned state %T, want [version, state]", wrap[0])
	}
	version, ok := pair[0].(uint64)
	if !ok {
		return bad("version %T, want uint64", pair[0])
	}
	if version != chainDepStateVersionPraos {
		return bad("unsupported serialisation version %d (want %d/Praos); pre-Babbage TPraos state is not supported",
			version, chainDepStateVersionPraos)
	}
	state, ok := pair[1].([]any)
	if !ok {
		return bad("state %T, want list", pair[1])
	}
	if len(state) != chainDepStatePraosFields {
		return bad("state has %d fields, want %d", len(state), chainDepStatePraosFields)
	}
	candidate, ok, err = decodeNonce(state[3])
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, fmt.Errorf("candidate nonce is still neutral: the next epoch nonce is not computable")
	}
	// A neutral lastEpochBlockNonce is the identity element of the nonce
	// blend (it only occurs in the earliest epochs); it contributes no
	// bytes, which nextEpochNonce handles as a nil value.
	lastEpochBlockNonce, _, err = decodeNonce(state[7])
	if err != nil {
		return nil, nil, err
	}
	return candidate, lastEpochBlockNonce, nil
}

// decodeNonce decodes a Haskell Nonce sum-type ([1, 32 bytes] or [0]),
// reporting whether the nonce is set.
func decodeNonce(v any) (bytes []byte, set bool, err error) {
	nonce, ok := v.([]any)
	if !ok {
		return nil, false, fmt.Errorf("nonce %T, want list", v)
	}
	if len(nonce) == 1 {
		tag, ok := nonce[0].(uint64)
		if !ok || tag != nonceTagNone {
			return nil, false, fmt.Errorf("malformed neutral nonce %v", nonce)
		}
		return nil, false, nil
	}
	if len(nonce) != 2 {
		return nil, false, fmt.Errorf("nonce list with %d elements, want 1 or 2", len(nonce))
	}
	tag, ok := nonce[0].(uint64)
	if !ok || tag != nonceTagSet {
		return nil, false, fmt.Errorf("unsupported nonce tag %v, want %d", nonce[0], nonceTagSet)
	}
	bytes, ok = nonce[1].([]byte)
	if !ok {
		return nil, false, fmt.Errorf("nonce contents %T, want bytes", nonce[1])
	}
	if len(bytes) != nonceSize {
		return nil, false, fmt.Errorf("nonce of %d bytes, want %d", len(bytes), nonceSize)
	}
	return bytes, true, nil
}

// nextEpochNonce computes the next epoch's eta0 as
// blake2b_256(candidateNonce || lastEpochBlockNonce), the same formula as
// cncli's generate_epoch_nonce with neutral extra entropy. A nil
// lastEpochBlockNonce (neutral) contributes nothing.
func nextEpochNonce(candidate, lastEpochBlockNonce []byte) (string, error) {
	if len(candidate) != nonceSize {
		return "", fmt.Errorf("candidate nonce of %d bytes, want %d", len(candidate), nonceSize)
	}
	if len(lastEpochBlockNonce) != 0 && len(lastEpochBlockNonce) != nonceSize {
		return "", fmt.Errorf("last epoch block nonce of %d bytes, want 0 or %d", len(lastEpochBlockNonce), nonceSize)
	}
	hash, err := blake2b.New(nonceSize, nil)
	if err != nil {
		return "", fmt.Errorf("blake2b: %w", err)
	}
	// hash.Hash's Write never fails for blake2b
	_, _ = hash.Write(candidate)
	_, _ = hash.Write(lastEpochBlockNonce)
	return hex.EncodeToString(hash.Sum(nil)), nil
}
