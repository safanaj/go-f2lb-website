package v0

// The db-backed "leaderlog" endpoints: the per-epoch inputs that
// go-leaderlog-tool (llt) needs to compute a pool's leader schedule — the
// epoch nonce, the total active stake and the pool's active stake, for the
// Go/Set/Mark snapshot epochs. Everything except the pool's VRF skey, which
// stays private to the pool operator.
//
// The database queries live in pkg/db/leaderlog.go (ported from llt's
// live-verified db data source). The handlers here take a narrow interface so
// they can be unit-tested with a fake (leaderlog_test.go), and the error
// contract is:
//
//	400  malformed ?pool= / ?epoch=
//	404  well-formed but absent data (unknown pool, no nonce row yet)
//	503  database unavailable or behind (missing Go/Set nonce, query failure)
//
// Stake values are JSON strings: lovelace amounts exceed 2^53 and would lose
// precision as JSON numbers.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/safanaj/go-f2lb/pkg/db"
	"github.com/safanaj/go-f2lb/pkg/utils"
)

// leaderlogDB is the narrow db surface the leaderlog endpoints need.
// db.DBConn satisfies it; tests provide a fake.
type leaderlogDB interface {
	NonceFor(ctx context.Context, epoch int) (string, error)
	ActiveStakeFor(ctx context.Context, epoch int) (uint64, error)
	BlockHashFor(ctx context.Context, epoch int) (string, error)
	PoolStakeFor(ctx context.Context, poolIDBech32 string, epoch int) (uint64, error)
}

type epochInfoResponse struct {
	Epoch       int    `json:"epoch"`
	Nonce       string `json:"nonce"`
	ActiveStake string `json:"active_stake"`
	BlockHash   string `json:"block_hash"`
}

type poolStakeResponse struct {
	Pool      string `json:"pool"`
	Epoch     int    `json:"epoch"`
	PoolStake string `json:"pool_stake"`
}

type stakeSnapshotEntry struct {
	Epoch       int    `json:"epoch"`
	Nonce       string `json:"nonce"`
	ActiveStake string `json:"active_stake"`
	PoolStake   string `json:"pool_stake"`
}

type stakeSnapshotResponse struct {
	Pool string             `json:"pool"`
	Go   stakeSnapshotEntry `json:"go"`
	Set  stakeSnapshotEntry `json:"set"`
	Mark stakeSnapshotEntry `json:"mark"`
}

// RegisterLeaderlogApi registers the db-backed leaderlog endpoints on a gin
// router group, taking the database connection directly — for tools and
// tests that want just these endpoints without the full controller (e.g. the
// spike server used to verify them against the live database).
func RegisterLeaderlogApi(rg *gin.RouterGroup, dbc db.DBConn) {
	registerLeaderlogApi(rg, dbc)
}

// registerLeaderlogApi registers the leaderlog endpoints on rg. ldb is
// expected to be the controller's db.DBConn.
func registerLeaderlogApi(rg *gin.RouterGroup, ldb leaderlogDB) {
	rg.GET("/epoch_info", func(c *gin.Context) {
		epoch, ok := parseEpochQuery(c)
		if !ok {
			return
		}
		info, err := leaderlogEpochInfo(c.Request.Context(), ldb, epoch)
		if err != nil {
			respondLeaderlogError(c, err)
			return
		}
		c.IndentedJSON(http.StatusOK, epochInfoResponse{
			Epoch:       info.EpochNo,
			Nonce:       info.Nonce,
			ActiveStake: strconv.FormatUint(info.ActiveStake, 10),
			BlockHash:   info.BlockHash,
		})
	})

	rg.GET("/pool_stake", func(c *gin.Context) {
		pool, ok := parsePoolQuery(c)
		if !ok {
			return
		}
		epoch, ok := parseEpochQuery(c)
		if !ok {
			return
		}
		stake, err := ldb.PoolStakeFor(c.Request.Context(), pool, epoch)
		if err != nil {
			respondLeaderlogError(c, err)
			return
		}
		c.IndentedJSON(http.StatusOK, poolStakeResponse{
			Pool:      pool,
			Epoch:     epoch,
			PoolStake: strconv.FormatUint(stake, 10),
		})
	})

	rg.GET("/stake_snapshot", func(c *gin.Context) {
		pool, ok := parsePoolQuery(c)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		current := int(utils.CurrentEpoch())
		resp := stakeSnapshotResponse{Pool: pool}
		for _, e := range []struct {
			field string
			epoch int
		}{
			{"go", current - 1},
			{"set", current},
			{"mark", current + 1},
		} {
			nonce, err := ldb.NonceFor(ctx, e.epoch)
			if err != nil {
				if !errors.Is(err, db.ErrNoData) {
					respondLeaderlogError(c, err)
					return
				}
				// The E+1 nonce row appears only once the epoch starts
				// (epoch_stake leads epoch_param by one epoch), so an empty
				// Mark nonce is normal; a missing Go/Set nonce means the
				// database is behind.
				if e.field != "mark" {
					c.IndentedJSON(http.StatusServiceUnavailable, gin.H{
						"error": fmt.Sprintf("no nonce for epoch %d (the %s snapshot) in the database — is the db-sync behind?", e.epoch, e.field),
					})
					return
				}
				nonce = ""
			}
			active, err := ldb.ActiveStakeFor(ctx, e.epoch)
			if err != nil {
				respondLeaderlogError(c, err)
				return
			}
			poolStake, err := ldb.PoolStakeFor(ctx, pool, e.epoch)
			if err != nil {
				respondLeaderlogError(c, err)
				return
			}
			entry := stakeSnapshotEntry{
				Epoch:       e.epoch,
				Nonce:       nonce,
				ActiveStake: strconv.FormatUint(active, 10),
				PoolStake:   strconv.FormatUint(poolStake, 10),
			}
			switch e.field {
			case "go":
				resp.Go = entry
			case "set":
				resp.Set = entry
			case "mark":
				resp.Mark = entry
			}
		}
		c.IndentedJSON(http.StatusOK, resp)
	})
}

// leaderlogEpochInfo composes the per-epoch queries into a db.EpochInfo.
func leaderlogEpochInfo(ctx context.Context, ldb leaderlogDB, epoch int) (db.EpochInfo, error) {
	nonce, err := ldb.NonceFor(ctx, epoch)
	if err != nil {
		return db.EpochInfo{}, err
	}
	active, err := ldb.ActiveStakeFor(ctx, epoch)
	if err != nil {
		return db.EpochInfo{}, err
	}
	hash, err := ldb.BlockHashFor(ctx, epoch)
	if err != nil {
		return db.EpochInfo{}, err
	}
	return db.EpochInfo{
		EpochNo:     epoch,
		Nonce:       nonce,
		ActiveStake: active,
		BlockHash:   hash,
	}, nil
}

// respondLeaderlogError maps db errors to the HTTP error contract:
// ErrNoData → 404, everything else → 503.
func respondLeaderlogError(c *gin.Context, err error) {
	if errors.Is(err, db.ErrNoData) {
		c.IndentedJSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.IndentedJSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
}

// parseEpochQuery parses and validates the ?epoch= parameter.
func parseEpochQuery(c *gin.Context) (int, bool) {
	epoch, err := strconv.Atoi(strings.TrimSpace(c.Query("epoch")))
	if err != nil || epoch < 0 {
		c.IndentedJSON(http.StatusBadRequest, gin.H{"error": "invalid or missing epoch parameter"})
		return 0, false
	}
	return epoch, true
}

// bech32CharSet is the bech32 data charset (excludes 1, b, i, o).
const bech32CharSet = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

// validPoolID reports whether s is a well-formed bech32 pool id:
// "pool" + "1" + 51 bech32 data characters, 56 in total.
func validPoolID(s string) bool {
	if len(s) != 56 || !strings.HasPrefix(s, "pool1") {
		return false
	}
	for _, c := range s[5:] {
		if !strings.ContainsRune(bech32CharSet, c) {
			return false
		}
	}
	return true
}

// parsePoolQuery parses and validates the ?pool= parameter.
func parsePoolQuery(c *gin.Context) (string, bool) {
	pool := strings.TrimSpace(c.Query("pool"))
	if !validPoolID(pool) {
		c.IndentedJSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("invalid pool id %q", pool)})
		return "", false
	}
	return pool, true
}
