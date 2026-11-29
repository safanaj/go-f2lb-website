package v0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/safanaj/go-f2lb/pkg/db"
	"github.com/safanaj/go-f2lb/pkg/utils"
)

// fakeLeaderlogDB implements leaderlogDB with function fields, so each test
// configures exactly the behaviour it exercises.
type fakeLeaderlogDB struct {
	nonce  func(ctx context.Context, epoch int) (string, error)
	active func(ctx context.Context, epoch int) (uint64, error)
	hash   func(ctx context.Context, epoch int) (string, error)
	pool   func(ctx context.Context, pool string, epoch int) (uint64, error)
}

func (f *fakeLeaderlogDB) NonceFor(ctx context.Context, epoch int) (string, error) {
	return f.nonce(ctx, epoch)
}

func (f *fakeLeaderlogDB) ActiveStakeFor(ctx context.Context, epoch int) (uint64, error) {
	return f.active(ctx, epoch)
}

func (f *fakeLeaderlogDB) BlockHashFor(ctx context.Context, epoch int) (string, error) {
	return f.hash(ctx, epoch)
}

func (f *fakeLeaderlogDB) PoolStakeFor(ctx context.Context, pool string, epoch int) (uint64, error) {
	return f.pool(ctx, pool, epoch)
}

// staticDB returns a fake serving fixed maps (0 / "" / ErrNoData when absent).
type staticDB struct {
	nonces  map[int]string
	actives map[int]uint64
	hashes  map[int]string
	pools   map[string]map[int]uint64
	unknown map[string]bool // pools that are not in pool_hash at all
}

func (s *staticDB) NonceFor(_ context.Context, epoch int) (string, error) {
	n, ok := s.nonces[epoch]
	if !ok {
		return "", fmt.Errorf("no nonce for epoch %d in the database: %w", epoch, db.ErrNoData)
	}
	return n, nil
}

func (s *staticDB) ActiveStakeFor(_ context.Context, epoch int) (uint64, error) {
	return s.actives[epoch], nil
}

func (s *staticDB) BlockHashFor(_ context.Context, epoch int) (string, error) {
	return s.hashes[epoch], nil
}

func (s *staticDB) PoolStakeFor(_ context.Context, pool string, epoch int) (uint64, error) {
	if s.unknown[pool] {
		return 0, fmt.Errorf("unknown pool %s: %w", pool, db.ErrNoData)
	}
	return s.pools[pool][epoch], nil
}

// serve spins up a gin engine with the leaderlog endpoints on ldb and performs
// a GET request, returning the recorder.
func serve(t *testing.T, ldb leaderlogDB, path string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerLeaderlogApi(r.Group("/api/v0"), ldb)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	r.ServeHTTP(w, req)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("decoding response body %q: %v", w.Body.String(), err)
	}
	return m
}

// testPoolID is a well-formed mainnet pool id (f2lb main queue).
const testPoolID = "pool1q4f8t94fzl9eamju0km090z8sxaydk4na5pqjpklzuukjlr63u5"

func TestEpochInfoHandler(t *testing.T) {
	ldb := &staticDB{
		nonces:  map[int]string{670: "9e4332603ffb241e312cc70cbaaa07a89dc64d1e9a5fe460c86213940338fb2b"},
		actives: map[int]uint64{670: 21495937909689689},
		hashes:  map[int]string{670: "2c7bc4b8"},
	}
	w := serve(t, ldb, "/api/v0/epoch_info?epoch=670")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	if body["epoch"].(float64) != 670 {
		t.Errorf("epoch = %v, want 670", body["epoch"])
	}
	if got := body["nonce"].(string); got != ldb.nonces[670] {
		t.Errorf("nonce = %v", got)
	}
	// stakes must be served as strings, and must survive uint64 precision
	if got := body["active_stake"].(string); got != "21495937909689689" {
		t.Errorf("active_stake = %v, want \"21495937909689689\"", got)
	}
	if got := body["block_hash"].(string); got != "2c7bc4b8" {
		t.Errorf("block_hash = %v", got)
	}
}

func TestEpochInfoHandlerNoDataYet(t *testing.T) {
	ldb := &staticDB{}
	w := serve(t, ldb, "/api/v0/epoch_info?epoch=671")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	if body := decodeBody(t, w); body["error"] == nil {
		t.Errorf("expected an error body, got %v", body)
	}
}

func TestEpochInfoHandlerDBError(t *testing.T) {
	ldb := &fakeLeaderlogDB{
		nonce: func(context.Context, int) (string, error) {
			return "", errors.New("connection refused")
		},
	}
	w := serve(t, ldb, "/api/v0/epoch_info?epoch=670")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
}

func TestEpochInfoHandlerBadParams(t *testing.T) {
	ldb := &staticDB{}
	for _, q := range []string{
		"/api/v0/epoch_info",             // missing
		"/api/v0/epoch_info?epoch=abc",   // not a number
		"/api/v0/epoch_info?epoch=-1",    // negative
		"/api/v0/pool_stake?epoch=670",   // missing pool
		"/api/v0/pool_stake?epoch=abc",   // bad epoch
		"/api/v0/stake_snapshot",         // missing pool
		"/api/v0/stake_snapshot?pool=xy", // malformed pool
	} {
		if w := serve(t, ldb, q); w.Code != http.StatusBadRequest {
			t.Errorf("GET %s: status = %d, want 400", q, w.Code)
		}
	}
}

func TestPoolStakeHandler(t *testing.T) {
	ldb := &staticDB{
		pools: map[string]map[int]uint64{
			testPoolID: {670: 130090847130434},
		},
	}
	w := serve(t, ldb, "/api/v0/pool_stake?pool="+testPoolID+"&epoch=670")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	if body["pool"].(string) != testPoolID {
		t.Errorf("pool = %v", body["pool"])
	}
	if got := body["pool_stake"].(string); got != "130090847130434" {
		t.Errorf("pool_stake = %v, want a string", got)
	}
	if body["epoch"].(float64) != 670 {
		t.Errorf("epoch = %v, body %v", body["epoch"], body)
	}
}

func TestPoolStakeHandlerUnknownPool(t *testing.T) {
	ldb := &staticDB{unknown: map[string]bool{testPoolID: true}}
	w := serve(t, ldb, "/api/v0/pool_stake?pool="+testPoolID+"&epoch=670")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
}

func TestPoolStakeHandlerKnownButEmpty(t *testing.T) {
	// a pool registered in pool_hash but without stake rows in that epoch
	ldb := &staticDB{pools: map[string]map[int]uint64{testPoolID: {}}}
	w := serve(t, ldb, "/api/v0/pool_stake?pool="+testPoolID+"&epoch=670")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	if got := decodeBody(t, w)["pool_stake"].(string); got != "0" {
		t.Errorf("pool_stake = %v, want \"0\"", got)
	}
}

func snapshotFixtures(t *testing.T) *staticDB {
	t.Helper()
	cur := int(utils.CurrentEpoch())
	return &staticDB{
		nonces: map[int]string{
			cur - 1: "nonce-e-minus-one",
			cur:     "nonce-e",
			// cur+1 deliberately absent: the Mark nonce appears only once
			// the epoch starts
		},
		actives: map[int]uint64{cur - 1: 111, cur: 222, cur + 1: 333},
		pools: map[string]map[int]uint64{
			testPoolID: {cur - 1: 11, cur: 22, cur + 1: 33},
		},
	}
}

func TestStakeSnapshotHandler(t *testing.T) {
	ldb := snapshotFixtures(t)
	cur := int(utils.CurrentEpoch())

	w := serve(t, ldb, "/api/v0/stake_snapshot?pool="+testPoolID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	if body["pool"].(string) != testPoolID {
		t.Errorf("pool = %v", body["pool"])
	}
	want := map[string]struct {
		epoch       float64
		nonce       string
		activeStake string
		poolStake   string
	}{
		"go":   {float64(cur - 1), "nonce-e-minus-one", "111", "11"},
		"set":  {float64(cur), "nonce-e", "222", "22"},
		"mark": {float64(cur + 1), "", "333", "33"}, // empty nonce: not yet
	}
	for kind, exp := range want {
		got, ok := body[kind].(map[string]any)
		if !ok {
			t.Fatalf("%s entry missing or malformed: %v", kind, body)
		}
		if got["epoch"].(float64) != exp.epoch {
			t.Errorf("%s.epoch = %v, want %v", kind, got["epoch"], exp.epoch)
		}
		if got["nonce"].(string) != exp.nonce {
			t.Errorf("%s.nonce = %v, want %q", kind, got["nonce"], exp.nonce)
		}
		if got["active_stake"].(string) != exp.activeStake {
			t.Errorf("%s.active_stake = %v, want %q", kind, got["active_stake"], exp.activeStake)
		}
		if got["pool_stake"].(string) != exp.poolStake {
			t.Errorf("%s.pool_stake = %v, want %q", kind, got["pool_stake"], exp.poolStake)
		}
	}
}

func TestStakeSnapshotHandlerDBBehind(t *testing.T) {
	// the Go nonce (E-1) missing: the db is behind
	cur := int(utils.CurrentEpoch())
	ldb := &staticDB{
		nonces:  map[int]string{cur: "nonce-e"},
		actives: map[int]uint64{cur: 222},
		pools:   map[string]map[int]uint64{testPoolID: {cur: 22}},
	}
	w := serve(t, ldb, "/api/v0/stake_snapshot?pool="+testPoolID)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
}

func TestStakeSnapshotHandlerUnknownPool(t *testing.T) {
	ldb := snapshotFixtures(t)
	ldb.unknown = map[string]bool{testPoolID: true}
	w := serve(t, ldb, "/api/v0/stake_snapshot?pool="+testPoolID)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
}

func TestStakeSnapshotHandlerDBError(t *testing.T) {
	ldb := &fakeLeaderlogDB{
		nonce: func(context.Context, int) (string, error) {
			return "", errors.New("connection refused")
		},
	}
	w := serve(t, ldb, "/api/v0/stake_snapshot?pool="+testPoolID)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
}

func TestValidPoolID(t *testing.T) {
	valid := []string{
		testPoolID,
		"pool19peeq2czwunkwe3s70yuvwpsrqcyndlqnxvt67usz98px57z7fk",
		"pool1w728ekz4fs2f33qmqf7047hvwsmarjrv5l575ncnh7hkc0zdhgz",
	}
	for _, id := range valid {
		if !validPoolID(id) {
			t.Errorf("validPoolID(%q) = false, want true", id)
		}
	}
	invalid := []string{
		"",
		"pool1",
		testPoolID[:55],  // 55 chars
		testPoolID + "q", // 57 chars
		"stake1ux5nv4v5xf0z6ud0xxeh4ma3243dlfqkdef59delku56j2g9alllm",
		strings.ToUpper(testPoolID),       // uppercase
		testPoolID[:55] + "b",             // 'b' not in bech32
		testPoolID[:55] + "i",             // 'i' not in bech32
		testPoolID[:55] + "o",             // 'o' not in bech32
		testPoolID[:55] + "1",             // '1' not in the data charset
		"pool1" + strings.Repeat("'", 51), // quote (injection)
	}
	for _, id := range invalid {
		if validPoolID(id) {
			t.Errorf("validPoolID(%q) = true, want false", id)
		}
	}
}
