package ccli

// Library-based node tip query (gouroboros node-to-client protocols),
// replacing `cardano-cli query tip` for GetNodeTip.
//
// cardano-cli builds its `query tip` output from three node-to-client
// queries issued on the same connection (BlockFetch client is not
// involved): the current chain point (slot + block hash), the block
// number of that point and the epoch number. We do the same, but the
// epoch is read through the local-state-query on the acquired volatile
// tip, so that the three values are consistent with each other.
//
// This file reuses the socket configuration managed by this package
// (--cardano-node-socket-path, --fallback-cardano-node-socket-path, the
// CARDANO_NODE_SOCKET_PATH environment variable), see socketCandidates.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	ouroboros "github.com/blinklabs-io/gouroboros"
	"github.com/blinklabs-io/gouroboros/protocol/localstatequery"
)

// n2cDialTimeout bounds dialing the node-to-client socket.
const n2cDialTimeout = 5 * time.Second

// n2cQueryTimeout bounds a whole N2C exchange (dial + handshake +
// acquire + queries); on expiry the connection is torn down, which
// unblocks the pending query.
const n2cQueryTimeout = 30 * time.Second

// n2cQueryFunc is the body of a query performed on an acquired volatile
// tip: it runs on the connection's local-state-query goroutine.
type n2cQueryFunc func(lsq *localstatequery.Client) error

// withLocalStateQuery dials the node-to-client socket, performs the
// node-to-client handshake, acquires the volatile tip, runs fn and
// releases the tip. fn must only use the provided client and must not
// block forever: on timeout the connection is closed, which makes the
// pending query return with an error.
//
// The query runs on its own goroutine because the local-state-query
// client blocks on its result channel; closing the connection shuts the
// protocol down and unblocks it, so the goroutine cannot leak.
func withLocalStateQuery(pctx context.Context, socketPath string, fn n2cQueryFunc) error {
	ctx, cancel := context.WithTimeout(pctx, n2cQueryTimeout)
	defer cancel()

	conn, err := (&net.Dialer{Timeout: n2cDialTimeout}).DialContext(ctx, "unix", socketPath)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	o, err := ouroboros.NewConnection(
		ouroboros.WithConnection(conn),
		ouroboros.WithNetwork(ouroboros.NetworkMainnet),
		ouroboros.WithLocalStateQueryConfig(localstatequery.NewConfig()),
	)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("ouroboros connection: %w", err)
	}
	defer func() { _ = o.Close() }()

	done := make(chan error, 1)
	go func() {
		var err error
		defer func() { done <- err }()
		lsq := o.LocalStateQuery()
		if lsq == nil || lsq.Client == nil {
			err = fmt.Errorf("local-state-query client unavailable")
			return
		}
		if err = lsq.Client.AcquireVolatileTip(); err != nil {
			err = fmt.Errorf("AcquireVolatileTip: %w", err)
			return
		}
		defer func() { _ = lsq.Client.Release() }()
		err = fn(lsq.Client)
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("node query on %s: %w", socketPath, ctx.Err())
	}
}

// queryVolatileTipOverSockets runs fn against every configured socket, in
// priority order, until one answers. Errors are joined.
func queryVolatileTipOverSockets(ctx context.Context, fn n2cQueryFunc) error {
	sockets := socketCandidates()
	if len(sockets) == 0 {
		return fmt.Errorf(
			"no usable cardano-node socket: configure --cardano-node-socket-path, " +
				"--fallback-cardano-node-socket-path or CARDANO_NODE_SOCKET_PATH")
	}
	var errs []error
	for _, sp := range sockets {
		err := withLocalStateQuery(ctx, sp, fn)
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("socket %s: %w", sp, err))
	}
	return errors.Join(errs...)
}

// GetNodeTip returns the current tip of the cardano node reachable on
// the configured socket(s), replacing `cardano-cli query tip`.
//
// The tip is read over the node-to-client protocol: the chain point
// (slot, hash) and the block number are the top-level queries
// GetCurrentPoint / GetChainBlockNo, while the epoch comes from the
// local-state-query GetCurrentEpoch on the acquired volatile tip.
//
// When no socket is configured/usable, or every socket fails, the old
// cardano-cli based query is used as an explicit fallback, so that
// deployments without a node socket (or with an incompatible one) keep
// working.
func GetNodeTip(ctx context.Context) (*NodeTip, error) {
	tip, err := queryNodeTip(ctx)
	if err == nil {
		return tip, nil
	}
	n2cErr := err
	tip, cliErr := getNodeTipCardanoCli(ctx)
	if cliErr != nil {
		return nil, fmt.Errorf("node-to-client query failed (%w), cardano-cli fallback failed (%v)", n2cErr, cliErr)
	}
	return tip, nil
}

// queryNodeTip performs the tip queries over the node-to-client protocol
// on the first usable configured socket.
func queryNodeTip(ctx context.Context) (*NodeTip, error) {
	tip := &NodeTip{}
	err := queryVolatileTipOverSockets(ctx, func(lsq *localstatequery.Client) error {
		// Slot and block hash of the tip.
		point, err := lsq.GetChainPoint()
		if err != nil {
			return fmt.Errorf("GetChainPoint: %w", err)
		}
		// Block number of the tip.
		blockNo, err := lsq.GetChainBlockNo()
		if err != nil {
			return fmt.Errorf("GetChainBlockNo: %w", err)
		}
		// Epoch of the acquired (volatile) tip.
		epoch, err := lsq.GetEpochNo()
		if err != nil {
			return fmt.Errorf("GetEpochNo: %w", err)
		}
		tip.Slot = point.Slot
		tip.Hash = fmt.Sprintf("%x", point.Hash)
		if blockNo < 0 {
			return fmt.Errorf("negative block number %d", blockNo)
		}
		tip.Block = uint64(blockNo)
		if epoch < 0 {
			return fmt.Errorf("negative epoch %d", epoch)
		}
		tip.Epoch = uint64(epoch)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tip, nil
}
