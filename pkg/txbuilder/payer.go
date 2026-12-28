// Package txbuilder implements the "payer": a service that builds partially
// signed Cardano stake delegation transactions on behalf of the members of
// the coalition, pays for them, and finds again its own UTxOs thanks to the
// transaction metadata (label 674, "F2LB: <member>").
//
// The transaction is built with pkg/cardanotx and signed with the payer
// key only: the member adds the witness of the stake certificate with
// their own wallet before submitting it, then tells the payer through
// SubmittedTx (or CanceledTx when they give up).
//
// The service is optional: it only runs when --secrets-path (and
// --secrets-passphrase) are given, see flags.go. All the state is owned by
// a single goroutine (Payer.Run) and reached through channels.
package txbuilder

import (
	"context"
	"os"
	"time"

	"github.com/safanaj/go-f2lb/pkg/cardanotx"
	"github.com/safanaj/go-f2lb/pkg/logging"
)

const (
	refreshInterval = 30 * time.Minute // periodic refresh of the chain view
	// after a submission Koios needs some time to index the change UTxO
	refreshAfterSubmission = 20 * time.Second
	// a pending transaction is canceled just after its TTL expired
	cancelAfter = txTTL + time.Second
	// let the loop process the cancellation before asking for a refresh
	cancelToRefreshDelay = 100 * time.Millisecond
)

// txDone is the notification of the outcome of a pending transaction.
type txDone struct {
	hash      string
	submitted bool
}

// delegReqData is a delegation request waited by a caller.
type delegReqData struct {
	saddr, poolid, member, utxoid string
	resCh                         chan string
}

// Payer is the delegation transactions builder service. The embedded
// logger is the one given to NewPayer.
type Payer struct {
	logging.Logger
	ctx     context.Context
	chain   chainSource
	secrets *Secrets
	st      *state

	refreshCh chan struct{}
	txDoneCh  chan txDone
	dumpCh    chan chan DumpPayerData
	delegCh   chan delegReqData
}

var (
	secretsFilePath, passphrase string
	payer                       *Payer
)

// GetPayer returns the running payer, nil when the service is disabled
// (no --secrets-path) or NewPayer has not been called yet.
func GetPayer() *Payer { return payer }

// NewPayer loads the secrets and starts the payer when --secrets-path is
// set, otherwise returns (nil, nil): the service is disabled.
func NewPayer(ctx context.Context, logger logging.Logger) (*Payer, error) {
	if secretsFilePath == "" {
		return nil, nil
	}
	if fi, err := os.Stat(secretsFilePath); err != nil {
		return nil, err
	} else if fi.IsDir() {
		return nil, ErrSecretsFilePathIsDir
	} else if fi.Mode().Perm()&0400 == 0 {
		return nil, ErrSecretsFilePathIsNotReadable
	}

	secrets, err := loadSecrets()
	if err != nil {
		return nil, err
	}

	p := &Payer{
		Logger:    logger,
		ctx:       ctx,
		chain:     newProdChain(ctx),
		secrets:   secrets,
		st:        newState(),
		refreshCh: make(chan struct{}),
		txDoneCh:  make(chan txDone),
		dumpCh:    make(chan chan DumpPayerData),
		delegCh:   make(chan delegReqData),
	}
	payer = p
	go func() {
		if err := p.Run(); err != nil {
			logger.Error(err, "payer loop terminated")
		}
	}()
	return p, nil
}

// GetAddress returns the bech32 address of the payer.
func (p *Payer) GetAddress() string { return p.secrets.Address }

// Run is the event loop of the payer, it returns when the context is
// canceled. It owns p.st: nothing else touches the state.
func (p *Payer) Run() error {
	p.Info("Payer started", "address", p.GetAddress())
	p.refresh()
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-p.ctx.Done():
			p.Info("Payer stopped")
			return nil
		case <-ticker.C:
			p.refresh()

		case <-p.refreshCh:
			p.refresh()
			p.emptyRefreshChannel()

		case done := <-p.txDoneCh:
			p.handleTxDone(done)

		case ch := <-p.dumpCh:
			ch <- p.dump()

		case req := <-p.delegCh:
			p.handleDelegation(req)
		}
	}
}

// refresh reloads the chain view; failures are logged and leave the
// current state untouched.
func (p *Payer) refresh() {
	if err := p.doRefresh(); err != nil {
		p.Error(err, "refresh of the payer UTxOs failed")
		return
	}
	p.V(2).Info("Payer UTxOs refreshed", "buckets", p.st.buckets, "pending", len(p.st.pending))
}

// doRefresh fetches the UTxOs of the payer and the metadata of the
// transactions that created them, and applies them to the state.
func (p *Payer) doRefresh() error {
	kutxos, err := p.chain.UTxOs(p.secrets.Address)
	if err != nil {
		return err
	}
	utxos := make([]UTxO, 0, len(kutxos))
	hashes := make([]string, 0, len(kutxos))
	seen := map[string]bool{}
	for _, k := range kutxos {
		u, err := koiosUTxOToUTxO(k)
		if err != nil {
			p.Error(err, "skipping utxo")
			continue
		}
		utxos = append(utxos, u)
		if !seen[k.TxHash] {
			seen[k.TxHash] = true
			hashes = append(hashes, k.TxHash)
		}
	}
	mds, err := p.chain.TxMetadata(hashes)
	if err != nil {
		return err
	}
	tx2bucket := map[string]string{}
	for txh, raw := range mds {
		if bucket, ok := bucketKeyFromMetadataJSON(raw); ok {
			tx2bucket[txh] = bucket
		}
	}
	p.st.refresh(utxos, tx2bucket)
	return nil
}

// emptyRefreshChannel drops the queued refresh requests, many requests
// result in a single refresh.
func (p *Payer) emptyRefreshChannel() {
	for {
		select {
		case <-p.refreshCh:
			continue
		default:
			return
		}
	}
}

// handleTxDone closes a pending transaction: submitted drops the UTxO (it
// is spent, the change UTxO appears with the next refresh, asked 20s
// later), canceled gives it back to its bucket.
func (p *Payer) handleTxDone(done txDone) {
	ptx, ok := p.st.txDone(done.hash, done.submitted)
	if !ok {
		p.V(2).Info("TX done for an unknown (already closed or expired) transaction", "hash", done.hash, "submitted", done.submitted)
		return
	}
	if done.submitted {
		p.Info("TX submitted", "hash", done.hash, "utxo", ptx.UTxO.String())
		time.AfterFunc(refreshAfterSubmission, p.Refresh)
		return
	}
	p.Info("TX canceled, utxo back to its bucket", "hash", done.hash, "utxo", ptx.UTxO.String(), "bucket", ptx.Bucket)
}

// handleDelegation serves a delegation request: picks a UTxO, builds and
// signs the transaction, moves the UTxO to pending and answers with the
// hex of the transaction ("" on any failure).
func (p *Payer) handleDelegation(req delegReqData) {
	var hint *cardanotx.UTxO
	if req.utxoid != "" {
		p.Info("Hint received", "utxoid", req.utxoid)
		h, err := parseUTxOHint(req.utxoid)
		if err != nil {
			// as before: a bad hint is ignored, the transaction is built without it
			p.Error(err, "ignoring invalid utxo hint", "utxoid", req.utxoid)
		}
		hint = h
	}
	// as in the original payer: a delegation without a member name (a pool
	// without ticker) is paid by the shared UTxOs and labelled "F2LB: shared"
	if req.member == "" {
		req.member = SharedBucket
	}
	if err := validateMember(req.member); err != nil {
		p.Error(err, "invalid member", "req", req.saddr)
		req.resCh <- ""
		return
	}

	utxo, bucket, ok := p.st.take(req.member)
	if !ok {
		p.Info("No utxo available for the delegation", "member", req.member)
		req.resCh <- ""
		return
	}
	p.st.startProcessing(utxo)
	tx, err := p.buildDelegationTx(p.ctx, req.saddr, req.poolid, req.member, utxo, hint)
	p.st.doneProcessing(utxo)
	if err != nil {
		p.Error(err, "build delegation tx failed", "member", req.member, "utxo", utxo.String())
		p.st.putBack(utxo, bucket)
		req.resCh <- ""
		return
	}
	p.st.markPending(tx.Hash, utxo, bucket, tx.TTLSlot)

	// the transaction is dropped and the utxo returned when nobody
	// submitted it before its TTL
	time.AfterFunc(cancelAfter, func() {
		p.CanceledTx(tx.Hash)
		time.Sleep(cancelToRefreshDelay)
		p.Refresh()
	})

	req.resCh <- tx.Hex
}

// dump returns a copy of the state.
func (p *Payer) dump() DumpPayerData {
	d := DumpPayerData{
		Metadata2Utxo: map[string][]UTxO{},
		Utxos:         []UTxO{},
		Processing:    append([]UTxO{}, p.st.processing...),
		Pending:       map[string][]UTxO{},
	}
	for _, b := range p.st.bucketsSorted() {
		l := p.st.buckets[b]
		d.Metadata2Utxo[b] = append([]UTxO{}, l...)
		d.Utxos = append(d.Utxos, l...)
	}
	sortUTxOs(d.Utxos)
	for h, ptx := range p.st.pending {
		d.Pending[h] = []UTxO{ptx.UTxO}
	}
	return d
}

// BuildDelegationTx builds the partially signed delegation transaction of
// the stake address saddr to poolid, paid by the payer, with member as
// metadata message, and returns its hex, or "" on failure. utxoid is an
// optional UTxO hint ("<txhash>#<index>|<address>:<lovelace>"), see
// parseUTxOHint. The member must be a single word without colons: it is
// the name of the bucket whose UTxOs pay for the transaction (fallback on
// the shared ones) and the metadata message itself.
func (p *Payer) BuildDelegationTx(saddr, poolid, member, utxoid string) string {
	if saddr == "" || poolid == "" || member == "" {
		return ""
	}
	resCh := make(chan string, 1)
	p.delegCh <- delegReqData{saddr: saddr, poolid: poolid, member: member, utxoid: utxoid, resCh: resCh}
	return <-resCh
}

// Refresh asks for a reload of the chain view (coalesced).
func (p *Payer) Refresh() { p.refreshCh <- struct{}{} }

// SubmittedTx tells the payer that the member submitted the transaction.
func (p *Payer) SubmittedTx(hash string) { p.txDoneCh <- txDone{hash: hash, submitted: true} }

// CanceledTx tells the payer that the transaction was given up: its UTxO
// is available again.
func (p *Payer) CanceledTx(hash string) { p.txDoneCh <- txDone{hash: hash, submitted: false} }

// DumpInto sends a copy of the state to the channel.
func (p *Payer) DumpInto(outCh chan DumpPayerData) { p.dumpCh <- outCh }
