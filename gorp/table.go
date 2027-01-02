// Copyright 2027 Synnax Labs, Inc.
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
	"reflect"
	"slices"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/types"
	"go.uber.org/zap"
)

// TableConfig configures a Table opened via OpenTable.
type TableConfig[K Key, E Entry[K]] struct {
	// DB is the Gorp DB the Table is backed by.
	DB *DB
	// Migrations is the ordered set of versioned migrations to run before the Table is
	// usable. Already-applied migrations are skipped.
	Migrations []Migration
	// Indexes is the set of secondary indexes to register on this table. DB.Run
	// populates each index from one scan of the table after OpenTable returns, then
	// every write to the table's entries keeps it in sync while the table is open. See
	// NewLookupIndex, NewSortedIndex, and NewSearchIndex for constructing index values.
	Indexes []Index[K, E]
	// Name names the table for references. A Reference names its target tables by
	// this name, and two open tables on one DB cannot share it. Defaults to the name
	// of E.
	Name string
	// References are the fields of E that hold the keys of other entries. See
	// NewKeyReference and NewTargetReference.
	References []Reference[K, E]
	// LinksAnyOwner lets the entries of the table hold entries of any owner. See
	// KeyReferenceConfig.Owner.
	LinksAnyOwner bool
	// OnRewrite runs in the transaction of each delete that detaches, drops, or inlines
	// a target in an entry of the table, and of each Retarget that moves an entry to a
	// new target, after Gorp writes the entry. It gets the entry as written. An error
	// fails the delete or the Retarget.
	OnRewrite func(ctx context.Context, tx Tx, e E) error
	// OnTargetSet maps the name of a table to a hook. The hook runs in the transaction
	// of each write that sets an entry of that table which an entry of this table
	// depends on, after Gorp writes it, with the dependent entry. An entry depends on
	// each entry it holds through a Use reference, and on each entry that one of those
	// reaches through references of any kind. Hooks of nearer entries run first. The
	// hook of an entry runs once for each entry that the write sets, so a hook must be
	// idempotent. HoldTargetHooks runs it once for many writes. An error fails the
	// write.
	OnTargetSet map[string]func(ctx context.Context, tx Tx, e E) error
	// Issued reports whether the table issued key k: a deleted entry's key counts, and
	// a key the table has not issued yet does not. A Weak reference may point at the
	// table only when Issued is set.
	Issued func(k K) bool
	// IdempotencyData is true when the table's idempotency records hold data. Each
	// delete of an entry, a cascade included, then clears the data of every record
	// whose create made the entry.
	IdempotencyData bool
	// Instrumentation is used for migration and populate logging.
	alamos.Instrumentation
}

// Table provides a strongly typed interface for a specific entry type within a Gorp DB.
type Table[K Key, E Entry[K]] struct {
	// db is the Gorp DB the Table reads and writes through.
	db *DB
	// keyPrefix is the Gorp key prefix for entry type E.
	keyPrefix []byte
	// typeName is the name of entry type E.
	typeName string
	// indexes is the set of secondary indexes registered on the Table, references
	// included.
	indexes []Index[K, E]
	// name is the name of the table in the DB's registry.
	name string
	// references are the references registered on the Table.
	references []Reference[K, E]
	// owner is the Owner reference among references, or nil.
	owner Reference[K, E]
	// anyOwner is TableConfig.LinksAnyOwner.
	anyOwner bool
	// uniques are the unique indexes of the Table, which its checked writes check.
	uniques []checkedIndex[K, E]
	// reserved is true while the DB's registry holds typeName for the table.
	reserved bool
	// registered is true when the table is in the DB's registry.
	registered bool
	// closing closes when Close starts, to stop the populate of the indexes. Nil when
	// the table has no indexes.
	closing chan struct{}
	// populated closes when the populate of the indexes returns.
	populated chan struct{}
	// onRewrite is TableConfig.OnRewrite.
	onRewrite func(ctx context.Context, tx Tx, e E) error
	// onTargetSet is TableConfig.OnTargetSet.
	onTargetSet map[string]func(ctx context.Context, tx Tx, e E) error
	// issuedKey is TableConfig.Issued.
	issuedKey       func(k K) bool
	idempotencyData bool
}

// Close stops the populate of the indexes of the table, waits for it to return, and
// releases related resources.
func (t *Table[K, E]) Close() error {
	t.unregister()
	if len(t.indexes) > 0 {
		t.db.registry.removeIndexed(t.keyPrefix, t)
	}
	if t.closing != nil {
		close(t.closing)
		<-t.populated
		t.closing = nil
	}
	return nil
}

// OpenTable creates or opens a table for the given entry type. It runs the migrations
// in cfg.Migrations that have not yet run. After migrations complete, OpenTable
// returns immediately; DB.Run populates any secondary indexes in cfg.Indexes from one
// scan of the table. For a table with indexes or references, OpenTable waits for DB.Run
// to start, and returns an error when ctx ends first or DB.Run has stopped. It fails
// when the type name of E starts the type name of another open table, or the other way
// around: a table reads every key that starts with its type name.
//
// idx.Filter and SortedIndex.FilterRange inside Retrieve block the query until the
// index has finished populating. After populate completes the index serves queries
// normally. If populate fails, the failure is logged via cfg.Instrumentation, and every
// read of a failed index fails until the process restarts: its filters, idx.Get,
// Dependents, and the reference checks of each write and delete. OpenTable panics when
// E is not a pointer type.
func OpenTable[K Key, E Entry[K]](
	ctx context.Context,
	cfg TableConfig[K, E],
) (*Table[K, E], error) {
	mustBePointer[E]()
	typeName := types.Name[E]()
	if err := checkRecordPrefixes(typeName); err != nil {
		return nil, err
	}
	t := &Table[K, E]{
		db:              cfg.DB,
		keyPrefix:       key.NamedPrefix(typeName),
		typeName:        typeName,
		indexes:         slices.Clone(cfg.Indexes),
		name:            cfg.Name,
		references:      cfg.References,
		anyOwner:        cfg.LinksAnyOwner,
		onRewrite:       cfg.OnRewrite,
		onTargetSet:     cfg.OnTargetSet,
		issuedKey:       cfg.Issued,
		idempotencyData: cfg.IdempotencyData,
	}
	if t.name == "" {
		t.name = typeName
	}
	for _, idx := range cfg.Indexes {
		if u, ok := idx.(checkedIndex[K, E]); ok {
			t.uniques = append(t.uniques, u)
		}
	}
	if err := t.db.registry.reserve(typeName); err != nil {
		return nil, err
	}
	t.reserved = true
	// The migrations of other tables can write references to the table while its own
	// migrations run.
	if err := t.register(cfg.Name != ""); err != nil {
		t.unregister()
		return nil, err
	}
	if err := Migrate(ctx, MigrateConfig{
		DB:              cfg.DB,
		Namespace:       typeName,
		Migrations:      t.bindDangling(cfg.Migrations),
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		t.unregister()
		return nil, err
	}
	if len(t.indexes)+len(t.references) == 0 {
		return t, nil
	}
	if err := t.startPopulate(ctx, cfg); err != nil {
		return nil, err
	}
	return t, nil
}

// startPopulate starts the scan that populates the indexes and references of t, and
// returns once each index holds its populate lock. It unregisters t on failure.
func (t *Table[K, E]) startPopulate(ctx context.Context, cfg TableConfig[K, E]) error {
	var (
		inserts   []func(E)
		finishes  []func(error)
		locked    = make(chan struct{})
		closing   = make(chan struct{})
		populated = make(chan struct{})
	)
	if err := cfg.DB.goPopulate(ctx, func(ctx context.Context) {
		defer close(populated)
		<-locked
		t.runPopulate(ctx, closing, cfg.Instrumentation, inserts, finishes)
	}); err != nil {
		t.unregister()
		return err
	}
	if err := t.registerIndexes(); err != nil {
		close(closing)
		close(locked)
		<-populated
		t.unregister()
		return err
	}
	// Acquire each index's populate lock before OpenTable returns, so that no commit
	// reaches an index before the scan that would insert the same entry again.
	for _, idx := range t.indexes {
		insert, finish := idx.populate()
		inserts = append(inserts, insert)
		finishes = append(finishes, finish)
	}
	// From here on, a writer that no table binds stages its writes against the indexes.
	cfg.DB.registry.addIndexed(t.keyPrefix, t)
	close(locked)
	t.closing, t.populated = closing, populated
	return nil
}

// runPopulate scans the table once and feeds every registered index from the same scan.
// It stops when ctx ends or closing closes. It logs the terminal scan error and passes
// it to each index's finish closure.
func (t *Table[K, E]) runPopulate(
	ctx context.Context,
	closing <-chan struct{},
	ins alamos.Instrumentation,
	inserts []func(E),
	finishes []func(error),
) {
	var scanErr error
	defer func() {
		if scanErr != nil {
			ins.L.Error(
				"gorp index populate failed; every read of its indexes fails",
				zap.Error(scanErr),
			)
		}
		for _, f := range finishes {
			f(scanErr)
		}
	}()
	it, openErr := wrapReader[K, E](t.db, t.keyPrefix).OpenIterator(IterOptions{})
	if openErr != nil {
		scanErr = openErr
		return
	}
	defer func() {
		scanErr = errors.Combine(scanErr, errors.Combine(it.err, it.Close()))
	}()
	// Each entry decodes into one buffer, so the scan allocates no copy per entry.
	value := newScanBuffer[E]()
	for it.First(); it.Valid(); it.Next() {
		e, err := value.decode(it)
		if err != nil {
			scanErr = err
			return
		}
		select {
		case <-ctx.Done():
			scanErr = ctx.Err()
			return
		case <-closing:
			scanErr = errors.New("[gorp] - table closed")
			return
		default:
		}
		for _, insert := range inserts {
			insert(e)
		}
	}
}

// NewCreate returns a Create query builder bound to this Table. Writes through the
// returned query are visible to a Retrieve via idx.Filter in the same tx.
func (t *Table[K, E]) NewCreate() Create[K, E] {
	c := NewCreate[K, E]()
	c.keyPrefix = t.keyPrefix
	c.table = t
	return c
}

// NewUncheckedWriter returns a Writer that keeps the table's indexes current and skips
// its reference checks, unique checks, and delete plans. Use it only in a migration
// that writes before a target of the table's references opens.
func (t *Table[K, E]) NewUncheckedWriter(tx Tx) *Writer[K, E] {
	w := t.writer(tx, 0)
	return &w
}

// NewRetrieve returns a Retrieve query builder bound to this Table.
func (t *Table[K, E]) NewRetrieve() Retrieve[K, E] {
	r := NewRetrieve[K, E]()
	r.keyPrefix = t.keyPrefix
	return r
}

// NewUpdate returns an Update query builder bound to this Table. Writes through the
// returned query are visible to a Retrieve via idx.Filter in the same tx.
func (t *Table[K, E]) NewUpdate() Update[K, E] {
	u := NewUpdate[K, E]()
	u.retrieve.keyPrefix = t.keyPrefix
	u.table = t
	return u
}

// NewDelete returns a Delete query builder bound to this Table. Deletions through the
// returned query are visible to a Retrieve via idx.Filter in the same tx.
func (t *Table[K, E]) NewDelete() Delete[K, E] {
	d := NewDelete[K, E]()
	d.retrieve.keyPrefix = t.keyPrefix
	d.table = t
	return d
}

// checkRecordPrefixes fails when the keys of a table whose entry type is named typeName
// could mix with the idempotency records or the migration records.
func checkRecordPrefixes(typeName string) error {
	prefix := string(key.NamedPrefix(typeName))
	if overlaps(prefix, key.IdempotencyPrefix) {
		return errors.Newf(
			"[gorp] - table %q overlaps the prefix of idempotency records", typeName,
		)
	}
	if overlaps(prefix, key.MigrationPrefix) {
		return errors.Newf(
			"[gorp] - table %q overlaps the prefix of migration records", typeName,
		)
	}
	return nil
}

func overlaps(a, b string) bool {
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// scanBuffer is the one value that a scan decodes each entry into. Each decode reuses
// the value that E points to.
type scanBuffer[E any] struct {
	// value is the decoded entry.
	value E
	// pointee is the value that value points to.
	pointee reflect.Value
}

func newScanBuffer[E any]() *scanBuffer[E] {
	b := &scanBuffer[E]{pointee: reflect.New(reflect.TypeFor[E]().Elem())}
	var ok bool
	if b.value, ok = reflect.TypeAssert[E](b.pointee); !ok {
		panic("gorp: a scan buffer holds a value of a type that E does not point to")
	}
	return b
}

// decode zeroes the buffer, decodes the entry at the position of it into it, and
// returns the entry. The next decode changes the entry.
func (b *scanBuffer[E]) decode(it *Iterator[E]) (E, error) {
	b.pointee.Elem().SetZero()
	return b.value, it.decoder.Decode(it.Iterator.Value(), b.value)
}
