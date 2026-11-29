package db

// This file adds the "leaderlog" queries: the per-epoch inputs that
// go-leaderlog-tool (llt) needs to compute a pool's leader schedule — the
// epoch nonce (eta0), the total active stake and a pool's active stake.
//
// The SQL is ported verbatim from llt's db data source, where every query was
// run against the live cexplorer database and cross-checked to match Koios
// byte-for-byte (see go-leaderlog-tool/PLAN.md, §1 and §11). All queries use
// $1/$2 placeholders — never string interpolation (unlike the older
// getStakeAddressInfoFmt, which must not be used as a pattern here).
//
// Semantics (mirroring llt's db source):
//   - NonceFor: ErrNoData when the epoch_param row — or its nonce column —
//     is not present yet, e.g. for the upcoming epoch before it starts.
//   - ActiveStakeFor: 0 when the epoch has no epoch_stake rows yet.
//   - BlockHashFor: "" when absent (the hash is informational only).
//   - PoolStakeFor: 0 when the pool has no stake rows in the epoch, ErrNoData
//     when the pool id is not in pool_hash at all (a typo would otherwise
//     silently produce a zero-stake leaderlog).
//
// Note epoch_stake "leads" epoch_param by one epoch: the E+1 stake rows (the
// Mark snapshot) appear before the E+1 nonce does.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNoData reports that a requested row does not (yet) exist in the database.
// Callers distinguish it with errors.Is to map it to a not-found condition,
// as opposed to transport/execution failures.
var ErrNoData = errors.New("no data in the database")

// errDBNotAvailable is returned by every method when the connection could not
// be established at startup (db.NewDBConn returns a typed-nil conn in that
// case, and the controller keeps running without a database).
var errDBNotAvailable = errors.New("db connection not available")

// leaderlogQueryTimeout bounds each leaderlog query. The epoch_stake
// aggregations are the heavy ones (about a second on the live db).
const leaderlogQueryTimeout = 15 * time.Second

// EpochInfo is the per-epoch leaderlog input.
type EpochInfo struct {
	EpochNo     int
	Nonce       string // epoch nonce (eta0) as hex; "" when not yet in the db
	ActiveStake uint64 // total active stake in lovelace
	BlockHash   string // epoch-start block hash as hex; "" when absent
}

// The verified SQL (see the package comment).
const (
	epochNonceSQL        = `SELECT encode(nonce,'hex') FROM epoch_param WHERE epoch_no = $1`
	epochBlockHashSQL    = `SELECT encode(b.hash,'hex') FROM epoch_param ep JOIN block b ON b.id = ep.block_id WHERE ep.epoch_no = $1`
	epochActiveStakeSQL  = `SELECT COALESCE(SUM(amount),0)::bigint FROM epoch_stake WHERE epoch_no = $1`
	poolStakeForEpochSQL = `SELECT COALESCE(SUM(es.amount),0)::bigint FROM epoch_stake es JOIN pool_hash ph ON ph.id = es.pool_id WHERE ph.view = $1 AND es.epoch_no = $2`
	poolExistsSQL        = `SELECT 1 FROM pool_hash WHERE view = $1`
)

// leaderlogQueryContext bounds a query with the leaderlog timeout.
func (dbc *dbConn) leaderlogQueryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, leaderlogQueryTimeout)
}

// NonceFor returns the epoch nonce (eta0) for an epoch as hex.
func (dbc *dbConn) NonceFor(ctx context.Context, epoch int) (string, error) {
	if dbc == nil {
		return "", errDBNotAvailable
	}
	qctx, cancel := dbc.leaderlogQueryContext(ctx)
	defer cancel()

	var nonce string
	err := dbc.QueryRowContext(qctx, epochNonceSQL, epoch).Scan(&nonce)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("no nonce for epoch %d in the database: %w", epoch, ErrNoData)
	}
	if err != nil {
		return "", fmt.Errorf("querying epoch nonce (epoch %d): %w", epoch, err)
	}
	if strings.TrimSpace(nonce) == "" {
		// the row exists but the nonce column is still unset
		return "", fmt.Errorf("no nonce for epoch %d in the database: %w", epoch, ErrNoData)
	}
	return nonce, nil
}

// ActiveStakeFor returns the total active stake for an epoch in lovelace
// (0 when the epoch has no epoch_stake rows yet).
func (dbc *dbConn) ActiveStakeFor(ctx context.Context, epoch int) (uint64, error) {
	if dbc == nil {
		return 0, errDBNotAvailable
	}
	qctx, cancel := dbc.leaderlogQueryContext(ctx)
	defer cancel()

	// SUM(bigint) returns numeric; cast back to the lovelace domain.
	var total int64
	if err := dbc.QueryRowContext(qctx, epochActiveStakeSQL, epoch).Scan(&total); err != nil {
		return 0, fmt.Errorf("querying total active stake (epoch %d): %w", epoch, err)
	}
	if total < 0 {
		return 0, fmt.Errorf("negative total active stake %d for epoch %d", total, epoch)
	}
	return uint64(total), nil
}

// BlockHashFor returns the epoch-start block hash for an epoch as hex ("" when
// absent — the value is informational only).
func (dbc *dbConn) BlockHashFor(ctx context.Context, epoch int) (string, error) {
	if dbc == nil {
		return "", errDBNotAvailable
	}
	qctx, cancel := dbc.leaderlogQueryContext(ctx)
	defer cancel()

	var hash string
	err := dbc.QueryRowContext(qctx, epochBlockHashSQL, epoch).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("querying epoch block hash (epoch %d): %w", epoch, err)
	}
	return hash, nil
}

// PoolStakeFor returns the pool's active stake for an epoch in lovelace (0
// when the pool has no stake rows in the epoch). ErrNoData when the pool id
// is not in pool_hash at all.
func (dbc *dbConn) PoolStakeFor(ctx context.Context, poolIDBech32 string, epoch int) (uint64, error) {
	if dbc == nil {
		return 0, errDBNotAvailable
	}
	qctx, cancel := dbc.leaderlogQueryContext(ctx)
	defer cancel()

	var one int
	switch err := dbc.QueryRowContext(qctx, poolExistsSQL, poolIDBech32).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return 0, fmt.Errorf("unknown pool %s: %w", poolIDBech32, ErrNoData)
	case err != nil:
		return 0, fmt.Errorf("checking pool %s: %w", poolIDBech32, err)
	}

	var stake int64
	if err := dbc.QueryRowContext(qctx, poolStakeForEpochSQL, poolIDBech32, epoch).Scan(&stake); err != nil {
		return 0, fmt.Errorf("querying pool stake (pool %s, epoch %d): %w", poolIDBech32, epoch, err)
	}
	if stake < 0 {
		return 0, fmt.Errorf("negative pool stake %d for pool %s in epoch %d", stake, poolIDBech32, epoch)
	}
	return uint64(stake), nil
}
