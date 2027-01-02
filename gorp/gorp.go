// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"context"
	"io"
	"runtime/pprof"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"go.uber.org/zap"
)

// Wrap wraps the provided key-value database in a DB. Wrap a key-value database in
// one DB only: the indexes of a DB see no write made through another.
func Wrap(
	kv kv.DB,
	opts ...Option,
) *DB {
	o := newOptions(opts)
	return &DB{
		DB:       kv,
		options:  o,
		registry: newRegistry(),
		delivery: delivery{
			observer:    observe.New[Commit](),
			ins:         o.Instrumentation,
			waitWarning: o.WaitWarning,
		},
		run: runState{
			populates: make(chan func(context.Context)),
			stopped:   make(chan struct{}),
		},
	}
}

// DB is a wrapper around a kv.DB that queries can be executed against. DB implements
// the transaction (Tx) interface. A query that writes through a DB used as a Tx runs in
// a transaction of its own, and a read through it sees committed state only.
//
// Transactions of one DB run one at a time: each holds the lock of the DB alone from
// OpenTx until it commits or closes. WithSnapshot holds the lock shared, so snapshots
// run at the same time as each other but never during a transaction.
type DB struct {
	// DB is the underlying key-value store.
	kv.DB
	// options carries the encoding/instrumentation configuration applied
	// to every Tx opened from this DB.
	options
	// registry holds the tables that take part in references.
	registry *registry
	// lock is held alone by each open transaction and shared by each snapshot.
	lock sync.RWMutex
	// delivery delivers each commit to the readers of Observe.
	delivery delivery
	// run hands the index populates of tables to Run.
	run runState
}

type runState struct {
	// guard orders the start of Run against Close.
	guard lifetime.Guard
	// populates receives the index populates of tables while Run runs.
	populates chan func(context.Context)
	// stopped closes when Run stops receiving populates.
	stopped chan struct{}
}

var _ Tx = (*DB)(nil)

// OpenTx begins a new Tx against the DB. It blocks until no other Tx and no snapshot of
// the DB is open. A goroutine that opens a second Tx, or writes through the DB, while
// its first Tx is open deadlocks.
func (db *DB) OpenTx() Tx {
	start := time.Now()
	db.lock.Lock()
	if wait := time.Since(start); wait > db.WaitWarning {
		db.Instrumentation.L.Warn(
			"gorp transaction waited long for the write lock",
			zap.Duration("wait", wait),
		)
	}
	t := &tx{Tx: db.DB.OpenTx(), options: db.options, db: db, unlock: db.lock.Unlock}
	t.state.cleanups = t.state.inline[:0]
	return t
}

// Set sets key to value in a transaction of its own.
func (db *DB) Set(ctx context.Context, key, value []byte) error {
	return db.WithTx(ctx, func(tx Tx) error { return tx.Set(ctx, key, value) })
}

// Delete deletes key in a transaction of its own.
func (db *DB) Delete(ctx context.Context, key []byte) error {
	return db.WithTx(ctx, func(tx Tx) error { return tx.Delete(ctx, key) })
}

// inTx runs f against tx. When tx is a DB, f runs in a transaction of its own, so its
// reads and writes hold the write lock together.
func inTx(ctx context.Context, tx Tx, f func(tx Tx) error) error {
	if db, ok := tx.(*DB); ok {
		return db.WithTx(ctx, f)
	}
	return f(tx)
}

// txIdentity returns nil. DB has no per-tx state because operations against
// it commit directly.
func (db *DB) txIdentity() *txState { return nil }

// snapshot is the Snapshot that WithSnapshot passes to its callback. It has only read
// methods, so the callback cannot write through it.
type snapshot struct {
	kv.Reader
	encoding.Decoder
	// seq is the Seq of the last Commit that the snapshot reads.
	seq uint64
}

// SeqOf returns the Seq of the last Commit that snap reads: snap reads every commit
// with a lower or equal Seq, and no commit with a higher one. It panics unless
// DB.WithSnapshot passed snap.
func SeqOf(snap Snapshot) uint64 {
	s, ok := snap.(snapshot)
	if !ok {
		panic("[gorp] - SeqOf needs a snapshot that WithSnapshot passed")
	}
	return s.seq
}

// txIdentity returns nil, because a snapshot stages no writes.
func (snapshot) txIdentity() *txState { return nil }

// WithTx executes the callback within the provided transaction Tx. If the callback
// returns an error, the transaction is aborted, no writes are committed, and the
// error is returned. If the callback returns nil, the transaction is committed.
func (db *DB) WithTx(ctx context.Context, f func(tx Tx) error) (err error) {
	txn := db.OpenTx()
	defer func() {
		err = errors.Combine(err, txn.Close())
	}()
	if err = f(txn); err == nil {
		err = txn.Commit(ctx)
	}
	return err
}

// WithSnapshot runs f with a Snapshot of the DB and returns the error of f. No
// transaction of the DB opens while f runs, so the entries and indexes that f reads
// agree. Snapshots run at the same time as each other. f must not open a transaction,
// write through the DB, or call WithSnapshot, since each can deadlock. f can read a
// commit that is not yet durable, and a crash before its sync loses it.
func (db *DB) WithSnapshot(_ context.Context, f func(Snapshot) error) error {
	start := time.Now()
	db.lock.RLock()
	defer db.lock.RUnlock()
	if wait := time.Since(start); wait > db.WaitWarning {
		db.Instrumentation.L.Warn(
			"gorp snapshot waited long for the read lock",
			zap.Duration("wait", wait),
		)
	}
	return f(snapshot{Reader: db.DB, Decoder: db.Codec, seq: db.delivery.seq})
}

// Run populates the indexes of the tables that open on the DB until ctx ends. It then
// waits for the populates in progress to stop and returns nil. A populate that ctx ends
// leaves its indexes invalid. OpenTable for a table with indexes or references waits
// for Run to start and fails after Run stops. Commits to a table wait for its indexes
// to populate. Call Run once, and Close only after Run returns. A second Run, or a Run
// after Close, returns an error.
func (db *DB) Run(ctx context.Context) error {
	if err := db.run.guard.Begin(); err != nil {
		return err
	}
	defer db.run.guard.End()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(db.run.stopped)
	for {
		select {
		case populate := <-db.run.populates:
			wg.Go(func() {
				pprof.Do(ctx, pprof.Labels("routine", "gorp_index_populate"), populate)
			})
		case <-ctx.Done():
			return nil
		}
	}
}

// goPopulate hands populate to Run. It waits for Run to start, and returns an error
// when Run has stopped or ctx ends first.
func (db *DB) goPopulate(ctx context.Context, populate func(context.Context)) error {
	warn := time.NewTimer(db.WaitWarning)
	defer warn.Stop()
	for {
		select {
		case db.run.populates <- populate:
			return nil
		case <-db.run.stopped:
			return errors.New(
				"[gorp] - a table with indexes or references opened after DB.Run stopped",
			)
		case <-ctx.Done():
			return errors.Wrap(
				ctx.Err(),
				"[gorp] - a table with indexes or references waited for DB.Run",
			)
		case <-warn.C:
			db.Instrumentation.L.Warn("gorp table open waited long for DB.Run to start")
		}
	}
}

// Close closes the underlying DB. Call it only after Run returns: while Run runs, Close
// returns an error and closes nothing.
func (db *DB) Close() error {
	if _, err := db.run.guard.Close(); err != nil {
		return err
	}
	return db.DB.Close()
}

// ReferencedTables returns the names of the tables that a reference of an open table
// may point at, in ascending order.
func (db *DB) ReferencedTables() []string { return db.registry.referenced() }

// KV returns the underlying key-value storage backing the DB.
func (db *DB) KV() kv.DB { return db.DB }

// Tx extends the kv.Tx interface to provide gorp-required utilities for
// executing a strongly-typed, atomic transaction against a DB. To open a
// new transaction, call DB.OpenTx and pass it to the required queries
// or readers/writers.
//
// DB itself implements the Tx interface. Each query through a DB runs in a
// transaction of its own, so a caller can use the DB directly or group operations in
// one transaction.
//
// A Tx is a Snapshot that also sees its own writes. Tx is sealed through Snapshot.
//
// A transaction ends when its Commit returns, with any result, or its Close runs. Every
// later read, write, and Commit through it fails, and Close does nothing. Commit and
// Close must not run at the same time as other use of the transaction.
type Tx interface {
	Snapshot
	kv.Tx
	encoding.Codec
}

// Snapshot is the read interface of a DB. DB.WithSnapshot passes a Snapshot of
// committed state.
//
// Snapshot is sealed: the unexported txIdentity method prevents external packages from
// providing their own implementations.
type Snapshot interface {
	kv.Reader
	encoding.Decoder
	// txIdentity returns a state handle scoped to this transaction's lifetime. The
	// handle is stable from open through Commit or Close, so callers may use the
	// pointer as a map key. A nil return means the receiver is not a real transaction
	// (e.g. a DB used directly or a snapshot), and callers should treat the operation
	// as already committed.
	txIdentity() *txState
}

// Context is an extension of the built-in context.Context type that adds additional
// fields useful in Gorp callbacks.
type Context struct {
	// Context is the underlying request-scoped context.
	context.Context
	// Snapshot is the snapshot the query reads through. Under a Tx, it is the Tx, so a
	// read through it sees the writes of the transaction.
	Snapshot Snapshot
}

// newContext returns the Context of a query that reads through snap.
func newContext(ctx context.Context, snap Snapshot) Context {
	return Context{Context: ctx, Snapshot: snap}
}

// txState owns per-tx ephemeral state and runs cleanups when the owning transaction
// commits or closes. The pointer is stable for the lifetime of the transaction, so
// callers can use it as a map key. Cleanups receive committed=true once the writes of
// Commit are visible to reads and committed=false otherwise. They fire before the
// transaction releases the write lock.
type txState struct {
	// mu guards cleanups.
	mu sync.Mutex
	// cleanups is the list of hooks to invoke when the owning tx
	// commits or closes, in registration order.
	cleanups []func(committed bool)
	// ended is true once the transaction ends: its Commit returned, or its Close ran.
	ended atomic.Bool
	// inline holds the first cleanups of a transaction, so that registering them
	// allocates nothing.
	inline [8]func(committed bool)
	// committing is true during a commit attempt.
	committing atomic.Bool
	// changes is what the typed writes through the transaction changed. Only the
	// goroutine that writes through the transaction touches it.
	changes changeList
	// deriving counts the calls of Derive that are running on the transaction. Only
	// the goroutine that writes through the transaction touches it.
	deriving int
	// held holds the target hooks that wait while HoldTargetHooks runs its function on
	// the transaction. It is nil otherwise. Only the goroutine that writes through the
	// transaction touches it.
	held *heldHooks
	// moved holds the records whose owner a write changed since the last check of their
	// links in Commit. Only the goroutine that writes through the transaction touches
	// it.
	moved []Target
	// migrating is true for the transaction of Migrate. No owner check runs on its
	// writes: they carry stored links over, and a check would wait for the index of
	// the table that migrates, which loads only after the migration.
	migrating bool
	// attached holds the values of each Attachment. Only the goroutine that writes
	// through the transaction touches it.
	attached []attached
	// beforeCommit holds the work of BeforeCommit in registration order. Only the
	// goroutine that writes through the transaction touches it.
	beforeCommit []func(context.Context) error
	// afterEnd holds the hooks of AfterEnd in registration order. Only the goroutine
	// that writes through the transaction touches it.
	afterEnd []func(committed bool)
}

// BeforeCommit registers work to run when tx commits, before its writes reach the
// store. Work runs once, in registration order, and never when tx closes without a
// commit. An error from work stops the commit: Commit runs no later work, rolls tx
// back, and returns the error. Nothing undoes work that already ran when later work or
// the store commit fails. Work runs under the write lock, so it must not open a
// transaction or write through the DB. Call BeforeCommit on the goroutine that writes
// through tx. It panics when tx is a DB.
func BeforeCommit(tx Tx, work func(ctx context.Context) error) {
	state := tx.txIdentity()
	if state == nil {
		panic("[gorp] - BeforeCommit needs a transaction, not a DB")
	}
	state.beforeCommit = append(state.beforeCommit, work)
}

// AfterEnd registers fn to run once when tx ends. committed is true when the store
// commit of tx returned with its writes durable, and false when tx closes without a
// commit or its commit fails. Hooks run in registration order, after tx releases the
// write lock and before Commit or Close returns. A hook must not commit a change to the
// DB, because that commit waits for the delivery of tx's commit. Call AfterEnd on the
// goroutine that writes through tx. It panics when tx is a DB.
func AfterEnd(tx Tx, fn func(committed bool)) {
	state := tx.txIdentity()
	if state == nil {
		panic("[gorp] - AfterEnd needs a transaction, not a DB")
	}
	state.afterEnd = append(state.afterEnd, fn)
}

// runAfterEnd runs the hooks of AfterEnd once.
func (s *txState) runAfterEnd(committed bool) {
	hooks := s.afterEnd
	s.afterEnd = nil
	for _, fn := range hooks {
		fn(committed)
	}
}

// Committing reports whether a commit attempt is in flight.
func (s *txState) Committing() bool { return s.committing.Load() }

// OnCleanup registers a hook to run when the owning transaction commits or closes. The
// hook is invoked with committed=true once the writes of Commit are visible to reads,
// and committed=false otherwise (Close without prior Commit, or a failed Commit). Safe
// to call from any goroutine that holds a reference to the state handle.
func (s *txState) OnCleanup(fn func(committed bool)) {
	s.mu.Lock()
	s.cleanups = append(s.cleanups, fn)
	s.mu.Unlock()
}

// runCleanups invokes every registered hook exactly once in registration
// order, passing committed through to each, and then clears the list.
// Hooks themselves must not re-enter runCleanups on the same state.
func (s *txState) runCleanups(committed bool) {
	s.mu.Lock()
	hooks := s.cleanups
	s.cleanups = nil
	s.mu.Unlock()
	for _, h := range hooks {
		h(committed)
	}
}

// tx is the concrete Tx returned by DB.OpenTx.
type tx struct {
	// Tx is the underlying key-value transaction.
	kv.Tx
	// options carries the encoding/instrumentation configuration
	// inherited from the parent DB.
	options
	// state is the per-tx ephemeral state used to register and run
	// cleanups (e.g. index delta flushes).
	state txState
	// unlock releases the write lock of the DB. It is nil once the transaction ends.
	unlock func()
	// db is the DB that opened the transaction.
	db *DB
	// ticket is the place of the commit in the delivery order of db.
	ticket ticket
	// closed is true once Close ran.
	closed bool
}

// txDB returns the DB of tx, or nil when tx is neither a DB nor one of its
// transactions.
func txDB(t Tx) *DB {
	switch t := t.(type) {
	case *DB:
		return t
	case *tx:
		return t.db
	}
	return nil
}

var _ Tx = (*tx)(nil)

// txIdentity returns this tx's state handle.
func (t *tx) txIdentity() *txState { return &t.state }

// errTxEnded is the error of a read, a write, or a commit through a transaction that
// has ended: its Commit returned, or its Close ran.
var errTxEnded = errors.New("[gorp] - the transaction has ended")

// checkOpen returns errTxEnded when snap is a transaction that has ended.
func checkOpen(snap Snapshot) error {
	if s := scopeOf(snap); s != nil && s.ended.Load() {
		return errTxEnded
	}
	return nil
}

// Get implements kv.Reader. It fails with errTxEnded once the transaction ends.
func (t *tx) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if t.state.ended.Load() {
		return nil, nil, errTxEnded
	}
	return t.Tx.Get(key, opts...)
}

// OpenIterator implements kv.Reader. It fails with errTxEnded once the transaction
// ends.
func (t *tx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if t.state.ended.Load() {
		return nil, errTxEnded
	}
	return t.Tx.OpenIterator(opts)
}

// Set implements kv.Writer. It fails with errTxEnded once the transaction ends.
func (t *tx) Set(ctx context.Context, key, value []byte) error {
	if t.state.ended.Load() {
		return errTxEnded
	}
	return t.Tx.Set(ctx, key, value)
}

// Delete implements kv.Writer. It fails with errTxEnded once the transaction ends.
func (t *tx) Delete(ctx context.Context, key []byte) error {
	if t.state.ended.Load() {
		return errTxEnded
	}
	return t.Tx.Delete(ctx, key)
}

// Commit checks the links of each record whose owner changed (see
// KeyReferenceConfig.Owner), runs the work of BeforeCommit, commits the transaction,
// and returns once the store syncs its writes. An error from the check or the work
// rolls the transaction back. The write lock releases before the sync, once the writes
// are visible to reads. Hooks registered via state.OnCleanup run before the release,
// with committed=true once the writes are visible and committed=false otherwise. Then
// the hooks of AfterEnd and the readers of DB.Observe run. The release comes before
// them, because they can open a transaction. Commit fails once the transaction ends.
func (t *tx) Commit(ctx context.Context, opts ...any) error {
	if t.state.ended.Load() {
		return errTxEnded
	}
	if err := t.prepare(ctx); err != nil {
		t.end(false)
		t.state.runAfterEnd(false)
		return err
	}
	t.state.committing.Store(true)
	applied := kv.OnApplied(func() { t.end(true) })
	err := t.Tx.Commit(ctx, append(slices.Clip(opts), applied)...)
	t.end(err == nil)
	t.state.committing.Store(false)
	t.state.runAfterEnd(err == nil)
	t.db.delivery.run(ctx, t.ticket, &t.state)
	return err
}

// prepare checks the records whose owner changed and then runs the work of
// BeforeCommit. Nothing undoes that work, so the check comes first. It runs again for
// the records that the work moves.
func (t *tx) prepare(ctx context.Context) error {
	if err := t.checkMoved(ctx); err != nil {
		return err
	}
	for _, work := range t.state.beforeCommit {
		if err := work(ctx); err != nil {
			return err
		}
	}
	return t.checkMoved(ctx)
}

// checkMoved checks the links of the records whose owner changed since the last call.
func (t *tx) checkMoved(ctx context.Context) error {
	moved := t.state.moved
	if len(moved) == 0 {
		return nil
	}
	t.state.moved = nil
	return t.db.registry.checkMoves(ctx, t, moved)
}

// Close closes the transaction. When it has not committed, hooks registered via
// state.OnCleanup run with committed=false, and the transaction releases the write
// lock. A Close after the first does nothing.
func (t *tx) Close() error {
	if t.closed {
		return nil
	}
	t.closed = true
	err := t.Tx.Close()
	t.end(false)
	t.state.runAfterEnd(false)
	return err
}

// end runs the cleanups of the transaction, numbers a commit that changed a record or
// carries a value, and releases the write lock. Calls after the first do nothing.
func (t *tx) end(committed bool) {
	if t.unlock == nil {
		return
	}
	t.state.ended.Store(true)
	t.state.runCleanups(committed)
	if committed && (len(t.state.attached) > 0 || t.state.changes.changed()) {
		t.ticket = t.db.delivery.take()
	}
	t.unlock()
	t.unlock = nil
}

func checkForNilTx(method string, snap Snapshot) {
	if snap == nil {
		panic("[gorp] - nil transaction - please provide transaction to " + method)
	}
}
