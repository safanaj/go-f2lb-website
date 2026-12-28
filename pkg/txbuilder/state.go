package txbuilder

import (
	"sort"
	"strings"
	"time"
)

// Slots of validity of a built transaction: the TTL slot is the tip slot
// plus txTTLSlots (10 minutes on mainnet, a slot is one second).
const txTTLSlots = 600

// txTTL is txTTLSlots as a duration, for the timers.
const txTTL = txTTLSlots * time.Second

// pendingTx is a transaction built by the payer and handed to a member,
// waiting for SubmittedTx or CanceledTx.
type pendingTx struct {
	UTxO    UTxO      // the payer UTxO spent by the transaction
	Bucket  string    // the bucket the UTxO was taken from
	TTLSlot uint64    // TTL slot of the transaction
	Created time.Time // build time
}

// state is the bookkeeping of the payer, owned by the Run goroutine.
//
// buckets maps a bucket key (lowercased member name, or SharedBucket) to
// the UTxOs available to pay for a delegation of that member. tx2bucket is
// the reverse index (tx hash hex -> bucket) of the transactions that
// created them. pending maps the hash of the transactions in flight to
// their record: a UTxO spent by a pending transaction is NOT in the
// buckets until the transaction is canceled (it goes back) or submitted
// (it is spent, the next refresh shows the change UTxO).
type state struct {
	buckets    map[string][]UTxO
	tx2bucket  map[string]string
	pending    map[string]pendingTx
	processing []UTxO
}

func newState() *state {
	return &state{
		buckets:   map[string][]UTxO{},
		tx2bucket: map[string]string{},
		pending:   map[string]pendingTx{},
	}
}

// refresh replaces the chain view: utxos are the current UTxOs of the
// payer address, tx2bucket the bucket key of the transaction that created
// each of them (tx hashes without an entry, i.e. without an "F2LB:"
// metadata, are not delegation changes and are ignored). UTxOs currently
// spent by a pending transaction are left out of the buckets: they are
// still on chain until the transaction is submitted.
func (s *state) refresh(utxos []UTxO, tx2bucket map[string]string) {
	buckets := map[string][]UTxO{}
	t2b := map[string]string{}
pending:
	for _, u := range utxos {
		bucket, ok := tx2bucket[u.TxHashHex()]
		if !ok {
			continue
		}
		for _, p := range s.pending {
			if p.UTxO.TxHash == u.TxHash && p.UTxO.Index == u.Index {
				continue pending
			}
		}
		buckets[bucket] = append(buckets[bucket], u)
		t2b[u.TxHashHex()] = bucket
	}
	for _, b := range buckets {
		sortUTxOs(b)
	}
	s.buckets = buckets
	s.tx2bucket = t2b
}

// take removes and returns a UTxO to pay for a member: from the member
// bucket when it has one, else from the shared bucket.
func (s *state) take(member string) (UTxO, string, bool) {
	member = strings.ToLower(member)
	for _, bucket := range []string{member, SharedBucket} {
		if l := s.buckets[bucket]; len(l) > 0 {
			u := l[0]
			s.buckets[bucket] = l[1:]
			return u, bucket, true
		}
	}
	return UTxO{}, "", false
}

// putBack returns a UTxO to its bucket.
func (s *state) putBack(u UTxO, bucket string) {
	bucket = strings.ToLower(bucket)
	if bucket == "" {
		bucket = s.tx2bucket[u.TxHashHex()]
	}
	if bucket == "" {
		return
	}
	s.buckets[bucket] = append(s.buckets[bucket], u)
	sortUTxOs(s.buckets[bucket])
}

// markPending records a built transaction and its UTxO as in flight.
func (s *state) markPending(hash string, u UTxO, bucket string, ttlSlot uint64) {
	if bucket == "" {
		bucket = s.tx2bucket[u.TxHashHex()]
	}
	s.pending[hash] = pendingTx{UTxO: u, Bucket: bucket, TTLSlot: ttlSlot, Created: time.Now()}
}

// txDone closes a pending transaction: submitted means the UTxO is spent
// and disappears, otherwise it goes back to its bucket. It returns false
// when the hash is unknown.
func (s *state) txDone(hash string, submitted bool) (pendingTx, bool) {
	p, ok := s.pending[hash]
	if !ok {
		return p, false
	}
	delete(s.pending, hash)
	if !submitted {
		s.putBack(p.UTxO, p.Bucket)
	}
	return p, true
}

// isPending reports whether the UTxO is spent by a pending transaction.
func (s *state) isPending(u UTxO) bool {
	for _, p := range s.pending {
		if p.UTxO.TxHash == u.TxHash && p.UTxO.Index == u.Index {
			return true
		}
	}
	return false
}

func (s *state) startProcessing(u UTxO) { s.processing = append(s.processing, u) }

func (s *state) doneProcessing(u UTxO) {
	for i, p := range s.processing {
		if p.TxHash == u.TxHash && p.Index == u.Index {
			s.processing = append(s.processing[:i], s.processing[i+1:]...)
			return
		}
	}
}

// bucketsSorted returns the bucket keys in lexical order.
func (s *state) bucketsSorted() []string {
	keys := make([]string, 0, len(s.buckets))
	for k := range s.buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (u UTxO) less(o UTxO) bool {
	for i := range u.TxHash {
		if u.TxHash[i] != o.TxHash[i] {
			return u.TxHash[i] < o.TxHash[i]
		}
	}
	return u.Index < o.Index
}

func sortUTxOs(l []UTxO) {
	sort.Slice(l, func(i, j int) bool { return l[i].less(l[j]) })
}
