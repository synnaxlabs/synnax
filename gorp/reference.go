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
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/gorp/internal/keyset"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// OnDelete is what Gorp does to an entry when an entry it references is deleted.
type OnDelete uint8

const (
	// Restrict fails the delete while the referencing entry exists and the delete does
	// not remove it too.
	Restrict OnDelete = iota + 1
	// Cascade deletes the referencing entry along with its target.
	Cascade
	// Detach keeps the referencing entry and removes the deleted target from it.
	Detach
	// Inline keeps the referencing entry and replaces the deleted target in it with a
	// value read from the target.
	Inline
	// Weak keeps the referencing entry and the deleted target in it. A write checks
	// only that the target table issued the key, through TableConfig.Issued.
	Weak
)

// Target identifies an entry by the name of its table and its key in the text form
// that FormatKey returns.
type Target struct {
	// Table is the name of the target's table.
	Table string
	// Key is the target's primary key in the text form that FormatKey returns.
	Key string
}

// NewTarget returns the Target of the entry with key k in the table named table.
func NewTarget[K Key](table string, k K) Target {
	return Target{Table: table, Key: FormatKey(k)}
}

// LinkKind is what a link says about the record that holds it. The zero value is
// invalid.
type LinkKind uint8

const (
	// Place says where the record sits.
	Place LinkKind = iota + 1
	// Use says what the record depends on.
	Use
)

// Link points from a record to one of the targets that it holds.
type Link struct {
	// Target is the record that the link points at.
	Target Target
	// Kind is what the link says about the record that holds it.
	Kind LinkKind
	// Tag is the tag of the reference that holds the link. FilterReferenced selects
	// records by it, and a change of the tag alone shows as a removed link and an
	// added link.
	Tag uint8
}

// FormatKey returns the text form of k: the string itself for a string key, base 10
// for an integer key, and the 8-4-4-4-12 lowercase hex form for a 16-byte key. A
// Target holds a key in this form only.
func FormatKey[K Key](k K) string { return key.Format(k) }

// Reference is a field of E that holds the keys of other entries. Register it on a
// Table through TableConfig.References. Gorp then checks on every write that each
// target exists (for Weak, that it was issued), keeps an index from each target to the
// entries that hold it, and applies its OnDelete when a target is deleted. All of it
// runs in the caller's transaction.
//
// KeyReference and TargetReference implement Reference. Integrity holds within one
// node only.
type Reference[K Key, E Entry[K]] interface {
	Index[K, E]
	// validate checks the configuration of the reference for a table named table.
	validate(table string) error
	// bind registers the reference at position in the references of the table named
	// owner.
	bind(owner string, position int)
	// detachTarget removes target from e. It reports false when the reference has no
	// Detach.
	detachTarget(e E, target Target) bool
	// dropTarget removes from e the part that holds target, through the reference's
	// Drop. It does nothing when the reference has no Drop.
	dropTarget(e E, target Target)
	// retargetTargets moves e from each target that moves holds to the target it maps
	// to.
	retargetTargets(ctx context.Context, tx Tx, e E, moves map[Target]Target) error
	// inlineTarget replaces target in e through the reference's Inline.
	inlineTarget(ctx context.Context, tx Tx, e E, target Target) error
	// check validates the targets that e holds against tx, for a write of e to t. It
	// reports whether the index already holds those targets for e, with the changes of
	// tx applied. With relations false, it leaves the unique and acyclic checks to
	// checkRelations.
	check(
		ctx context.Context,
		tx Tx,
		t *Table[K, E],
		e E,
		relations bool,
	) (bool, error)
	// checkRelations checks that e holds no target that another entry holds through a
	// unique reference, and no cycle through an acyclic one.
	checkRelations(ctx context.Context, tx Tx, t *Table[K, E], e E) error
	entryLinks[K, E]
	registeredReference
}

// entryLinks is the part of a Reference that reads what one entry holds.
type entryLinks[K Key, E Entry[K]] interface {
	// targets returns the targets that e holds.
	targets(e E) []Target
	// links appends the links that e holds to out.
	links(out []Link, e E) []Link
	// indexedLinks appends to out the links that the index holds for the entry with key
	// k, with the changes of tx applied. It reports false when the index has not
	// loaded.
	indexedLinks(out []Link, tx Tx, k K) ([]Link, bool)
	// heldBy returns the targets that the index holds for the entry with key k, with
	// the changes of tx applied. It waits for the index to load.
	heldBy(ctx context.Context, tx Tx, k K) ([]Target, error)
}

// referenceSpec is the part of a reference that does not depend on its target type.
type referenceSpec struct {
	name     string
	tables   []string
	onDelete OnDelete
	kind     LinkKind
	// isOwner is true when the target owns the entry.
	isOwner bool
	unique  bool
	acyclic bool
	tag     uint8
	// textKeys is true when a target names its key as caller-provided text, which a
	// write must check against the text form of its table's keys.
	textKeys bool
	// detachable is true when the reference can remove a target from an entry.
	detachable bool
	// inlinable is true when the reference can replace a target in an entry.
	inlinable bool
	// tablesField names the config field that holds tables, for validation errors.
	tablesField string
	// owner is the name of the table the reference is registered on.
	owner string
	// position is the index of the reference in its table's references.
	position int
}

func (s *referenceSpec) validate(table string, targets bool) error {
	v := validate.New()
	v.NotEmptyString("name", s.name)
	v.Ternary(
		s.tablesField,
		len(s.tables) == 0 || slices.Contains(s.tables, ""),
		"must name at least one table",
	)
	v.Ternary("targets", !targets, "must be non-nil")
	v.Ternary(
		"on_delete",
		s.onDelete < Restrict || s.onDelete > Weak,
		"must be Restrict, Cascade, Detach, Inline, or Weak",
	)
	v.Ternary("kind", s.kind < Place || s.kind > Use, "must be Place or Use")
	v.Ternary("owner", s.isOwner && s.kind != Place, "requires kind Place")
	v.Ternary(
		"owner",
		s.isOwner && slices.Contains(s.tables, table),
		"cannot point at its own table",
	)
	v.Ternary(
		"detach",
		s.onDelete == Detach && !s.detachable,
		"must be set when on_delete is Detach",
	)
	v.Ternary(
		"on_delete",
		s.onDelete == Inline && s.textKeys,
		"cannot be Inline on a TargetReference",
	)
	v.Ternary(
		"inline",
		s.onDelete == Inline && !s.inlinable && !s.textKeys,
		"must be set when on_delete is Inline",
	)
	v.Ternary(
		"acyclic",
		s.acyclic && !slices.Contains(s.tables, table),
		"requires the reference to point at its own table",
	)
	return v.Error()
}

func (s *referenceSpec) canDetach() bool { return s.detachable }

// fieldErr returns a validation error on the reference's field.
func (s *referenceSpec) fieldErr(format string, args ...any) error {
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, format, args...),
		s.name,
	)
}

// RestrictError is the validation error of a delete that a Restrict reference refuses.
type RestrictError struct {
	// Target is the entry the delete would remove.
	Target Target
	// Holder is the entry that holds Target and that the delete would keep.
	Holder Target
	// Reference is the name of the reference through which Holder holds Target.
	Reference string
}

// Error implements error.
func (e RestrictError) Error() string {
	return fmt.Sprintf(
		"cannot delete %s %s because %s %s references it through %s: %s",
		e.Target.Table,
		e.Target.Key,
		e.Holder.Table,
		e.Holder.Key,
		e.Reference,
		validate.ErrValidation,
	)
}

// Unwrap returns validate.ErrValidation.
func (RestrictError) Unwrap() error { return validate.ErrValidation }

// KeyReferenceConfig configures a KeyReference.
type KeyReferenceConfig[K Key, E Entry[K], T Key] struct {
	// Name names the reference in errors. Use the name of the field that holds it.
	//
	// [REQUIRED]
	Name string
	// Table is the name of the table that holds the targets.
	//
	// [REQUIRED]
	Table string
	// Targets returns the keys of the targets that e holds, or nil when it holds none.
	// It reads the stored entry and must not change it.
	//
	// [REQUIRED]
	Targets func(e E) []T
	// Locate returns the path to the first place in e that holds target, one segment
	// per field, index, or map key: ["targets", "0", "message", "bindings", "1",
	// "channel"]. A target fails a check at every place that holds it, so the first
	// place is a true answer. A write that fails on a target reports the path in place
	// of Name. Leave it nil when e holds its targets in one field.
	Locate func(e E, target T) []string
	// OnDelete is what happens to e when one of its targets is deleted.
	//
	// [REQUIRED]
	OnDelete OnDelete
	// Detach removes the target with key target from e. DropDangling calls it whatever
	// OnDelete is.
	//
	// [REQUIRED] when OnDelete is Detach.
	Detach func(e E, target T)
	// Drop removes from e the part that holds the target with key target, such as its
	// list entry or map entry. A delete calls it in place of failing on a Restrict
	// reference for each holder that DeleteEffects.Drop picks. Without it,
	// DeleteEffects.Drop fails for a holder of a deleted target.
	Drop func(e E, target T)
	// Retarget moves e from each target whose key to holds to the target with the key
	// that to maps it to, all at once. It can read other entries in tx. Its error fails
	// the retarget. Without it, Table.Retarget fails when e holds a moved target.
	Retarget func(ctx context.Context, tx Tx, e E, to map[T]T) error
	// Inline replaces the target with key target in e with a value it reads from the
	// target in tx. Gorp calls it before it deletes the target.
	//
	// [REQUIRED] when OnDelete is Inline.
	Inline func(ctx context.Context, tx Tx, e E, target T) error
	// Kind is the kind of the link from e to each of its targets.
	//
	// [REQUIRED]
	Kind LinkKind
	// Owner is true when the target owns e. An entry that belongs to an owner may hold,
	// through each Use reference of its table, only entries of the same owner and
	// entries with none, and an entry with no owner may hold only entries with none.
	// Gorp checks each link when a write adds it, and the links that a change of owner
	// affects when the transaction commits. A failed check returns an OwnerError. An
	// owner can have an owner itself: the last one of the chain counts. A chain cannot
	// return to its own table: a table whose Owner reference closes a loop of owners
	// fails to open. A table has at most one Owner reference, which holds at most one
	// target and has kind Place.
	Owner bool
	// Unique allows at most one entry to hold each target.
	Unique bool
	// Acyclic rejects a write that makes a chain of references within the table return
	// to its start. Table must be the table the reference is registered on.
	Acyclic bool
	// Tag groups references for FilterReferenced and appears in each Dependent.
	Tag uint8
	// Check returns an error when e may not hold target. A write of e calls it for each
	// target that e holds after the write, and fails with its error at the path that
	// Locate returns, or under Name when Locate is nil. An error that carries a
	// validate.PathError keeps its path, read from the root of e, so Check must not
	// pass on a pathed error from reading target.
	Check func(ctx context.Context, tx Tx, e E, target T) error
}

// KeyReference is a Reference to the entries of one table, which holds each target as
// a key of type T. Construct one with NewKeyReference.
type KeyReference[K Key, E Entry[K], T Key] struct {
	reference[K, E, T]
}

// NewKeyReference returns a KeyReference from cfg. OpenTable validates cfg.
func NewKeyReference[K Key, E Entry[K], T Key](
	cfg KeyReferenceConfig[K, E, T],
) *KeyReference[K, E, T] {
	table := cfg.Table
	return &KeyReference[K, E, T]{
		name:        cfg.Name,
		tables:      []string{table},
		tablesField: "table",
		onDelete:    cfg.OnDelete,
		kind:        cfg.Kind,
		isOwner:     cfg.Owner,
		unique:      cfg.Unique,
		acyclic:     cfg.Acyclic,
		tag:         cfg.Tag,
		detachable:  cfg.Detach != nil,
		inlinable:   cfg.Inline != nil,
		targetsOf:   cfg.Targets,
		locate:      cfg.Locate,
		detach:      cfg.Detach,
		drop:        cfg.Drop,
		retarget:    cfg.Retarget,
		inline:      cfg.Inline,
		checkTarget: cfg.Check,
		format:      func(t T) Target { return Target{Table: table, Key: key.Format(t)} },
		parse: func(target Target) (T, bool) {
			if target.Table != table {
				var zero T
				return zero, false
			}
			t, err := key.Parse[T](target.Key)
			return t, err == nil
		},
		store: index.NewMulti[*txState, K, T](index.DefaultRetained),
	}
}

// TargetReferenceConfig configures a TargetReference.
type TargetReferenceConfig[K Key, E Entry[K]] struct {
	// Name names the reference in errors. Use the name of the field that holds it.
	//
	// [REQUIRED]
	Name string
	// Tables are the names of the tables the reference may point at. A write whose
	// target is in any other table fails validation.
	//
	// [REQUIRED]
	Tables []string
	// Targets returns the targets that e holds, or nil when it holds none. It reads the
	// stored entry and must not change it.
	//
	// [REQUIRED]
	Targets func(e E) []Target
	// Locate returns the path to the first place in e that holds target. See
	// KeyReferenceConfig.Locate.
	Locate func(e E, target Target) []string
	// OnDelete is what happens to e when one of its targets is deleted. It cannot be
	// Inline.
	//
	// [REQUIRED]
	OnDelete OnDelete
	// Detach removes target from e. DropDangling calls it whatever OnDelete is.
	//
	// [REQUIRED] when OnDelete is Detach.
	Detach func(e E, target Target)
	// Drop removes from e the part that holds target. See KeyReferenceConfig.Drop.
	Drop func(e E, target Target)
	// Retarget moves e from each target that to holds to the target that to maps it to,
	// all at once. It can read other entries in tx. Its error fails the retarget.
	// Without it, Table.Retarget fails when e holds a moved target.
	Retarget func(ctx context.Context, tx Tx, e E, to map[Target]Target) error
	// Kind is the kind of the link from e to each of its targets.
	//
	// [REQUIRED]
	Kind LinkKind
	// Unique allows at most one entry to hold each target.
	Unique bool
	// Acyclic rejects a write that makes a chain of references within the table return
	// to its start. The table must be one of Tables.
	Acyclic bool
	// Tag groups references for FilterReferenced and appears in each Dependent.
	Tag uint8
}

// TargetReference is a Reference to the entries of any of several tables, which holds
// each target as a Target. A write fails validation when a target's key is not in the
// text form of its table's keys. Construct one with NewTargetReference.
type TargetReference[K Key, E Entry[K]] struct {
	reference[K, E, Target]
}

// NewTargetReference returns a TargetReference from cfg. OpenTable validates cfg.
func NewTargetReference[K Key, E Entry[K]](
	cfg TargetReferenceConfig[K, E],
) *TargetReference[K, E] {
	return &TargetReference[K, E]{
		name:        cfg.Name,
		tables:      cfg.Tables,
		tablesField: "tables",
		onDelete:    cfg.OnDelete,
		kind:        cfg.Kind,
		unique:      cfg.Unique,
		acyclic:     cfg.Acyclic,
		tag:         cfg.Tag,
		textKeys:    true,
		detachable:  cfg.Detach != nil,
		targetsOf:   cfg.Targets,
		locate:      cfg.Locate,
		detach:      cfg.Detach,
		drop:        cfg.Drop,
		retarget:    cfg.Retarget,
		format:      func(t Target) Target { return t },
		parse:       func(t Target) (Target, bool) { return t, true },
		store:       index.NewMulti[*txState, K, Target](index.DefaultRetained),
	}
}

// reference is the engine of a Reference whose targets are values of type T.
type reference[K Key, E Entry[K], T comparable] struct {
	referenceSpec
	targetsOf   func(e E) []T
	locate      func(e E, target T) []string
	detach      func(e E, target T)
	drop        func(e E, target T)
	retarget    func(ctx context.Context, tx Tx, e E, to map[T]T) error
	inline      func(ctx context.Context, tx Tx, e E, target T) error
	checkTarget func(ctx context.Context, tx Tx, e E, target T) error
	// format returns the Target of t.
	format func(t T) Target
	// parse returns the value of target, or false when the reference cannot hold it.
	parse func(target Target) (T, bool)
	store *index.Multi[*txState, K, T]
}

// Name implements Index.
func (r *reference[K, E, T]) Name() string { return r.name }

func (r *reference[K, E, T]) validate(table string) error {
	return r.referenceSpec.validate(table, r.targetsOf != nil)
}

func (r *reference[K, E, T]) bind(owner string, position int) {
	r.owner, r.position = owner, position
}

func (r *reference[K, E, T]) populate() (func(E), func(error)) {
	insert, finish := r.store.Populate()
	return func(entry E) { insert(entry.GorpKey(), r.targetsOf(entry)) },
		func(err error) { finish(populateErr(r.name, err)) }
}

func (r *reference[K, E, T]) stageSet(tx Tx, entry E) {
	k, held := entry.GorpKey(), r.targetsOf(entry)
	// Transactions run one at a time, so no other one stages k between the check and
	// the skip.
	if r.store.Current(scopeOf(tx), k, held) {
		return
	}
	r.store.Stage(tx.txIdentity(), k, held)
}

func (r *reference[K, E, T]) stageDelete(tx Tx, key K) {
	r.store.StageDelete(tx.txIdentity(), key)
}

func (r *reference[K, E, T]) targets(e E) []Target {
	held := r.targetsOf(e)
	if len(held) == 0 {
		return nil
	}
	out := make([]Target, len(held))
	for i, t := range held {
		out[i] = r.format(t)
	}
	return out
}

func (r *reference[K, E, T]) links(out []Link, e E) []Link {
	for _, t := range r.targetsOf(e) {
		out = append(out, Link{Target: r.format(t), Kind: r.kind, Tag: r.tag})
	}
	return out
}

func (r *reference[K, E, T]) indexedLinks(out []Link, tx Tx, k K) ([]Link, bool) {
	held, known := r.store.Held(scopeOf(tx), k)
	if !known {
		return out, false
	}
	for _, t := range held {
		out = append(out, Link{Target: r.format(t), Kind: r.kind, Tag: r.tag})
	}
	return out, true
}

func (r *reference[K, E, T]) heldBy(ctx context.Context, tx Tx, k K) ([]Target, error) {
	if err := r.store.Wait(ctx); err != nil {
		return nil, err
	}
	held, _ := r.store.Held(scopeOf(tx), k)
	if len(held) == 0 {
		return nil, nil
	}
	out := make([]Target, len(held))
	for i, t := range held {
		out[i] = r.format(t)
	}
	return out, nil
}

func (r *reference[K, E, T]) detachTarget(e E, target Target) bool {
	if r.detach == nil {
		return false
	}
	if t, ok := r.parse(target); ok {
		r.detach(e, t)
	}
	return true
}

func (r *reference[K, E, T]) dropTarget(e E, target Target) {
	if r.drop == nil {
		return
	}
	if t, ok := r.parse(target); ok {
		r.drop(e, t)
	}
}

func (r *reference[K, E, T]) canDrop() bool { return r.drop != nil }

func (r *reference[K, E, T]) canRetarget() bool { return r.retarget != nil }

func (r *reference[K, E, T]) retargetTargets(
	ctx context.Context,
	tx Tx,
	e E,
	moves map[Target]Target,
) error {
	to := make(map[T]T, len(moves))
	for from, target := range moves {
		f, fromOK := r.parse(from)
		t, toOK := r.parse(target)
		if !fromOK || !toOK {
			panic("[gorp] - Retarget got a target that its reference cannot parse")
		}
		to[f] = t
	}
	return r.retarget(ctx, tx, e, to)
}

func (r *reference[K, E, T]) inlineTarget(
	ctx context.Context,
	tx Tx,
	e E,
	target Target,
) error {
	t, ok := r.parse(target)
	if !ok {
		return nil
	}
	return r.inline(ctx, tx, e, t)
}

// Get returns the keys of the entries that hold any of targets, with the changes staged
// against snap applied. Pass a nil snap to skip staged changes. See LookupIndex.Get for
// its contract.
func (r *reference[K, E, T]) Get(
	ctx context.Context,
	snap Snapshot,
	targets ...T,
) ([]K, error) {
	return probe(ctx, r.store, snap, targets)
}

// Referenced returns those of targets that at least one entry holds, counting only the
// entries whose keys in accepts. It sees the changes staged against snap, and like Get,
// it counts the entries of a commit in flight, which can fail. in runs while the index
// is locked, so it must not read the index.
//
// Referenced waits for the index to populate, or for ctx to end. It fails if
// population failed.
func (r *reference[K, E, T]) Referenced(
	ctx context.Context,
	snap Snapshot,
	in func(K) bool,
	targets ...T,
) (set.Set[T], error) {
	if err := checkOpen(snap); err != nil {
		return nil, err
	}
	if err := r.store.Wait(ctx); err != nil {
		return nil, err
	}
	committing := r.store.CommittingEach(targets)
	held, err := r.store.HeldValues(scopeOf(snap), targets, in)
	if err != nil {
		return nil, err
	}
	for i, keys := range committing {
		if !held.Contains(targets[i]) && slices.ContainsFunc(keys, in) {
			held.Add(targets[i])
		}
	}
	return held, nil
}

// AllReferenced returns each target that at least one entry holds. It sees the changes
// staged against snap, and like Get, it counts the entries of a commit in flight, which
// can fail.
//
// AllReferenced waits for the index to populate, or for ctx to end. It fails if
// population failed.
func (r *reference[K, E, T]) AllReferenced(
	ctx context.Context,
	snap Snapshot,
) ([]T, error) {
	if err := checkOpen(snap); err != nil {
		return nil, err
	}
	if err := r.store.Wait(ctx); err != nil {
		return nil, err
	}
	held, err := r.indexedValues(snap)
	if err != nil {
		return nil, err
	}
	return held.Slice(), nil
}

func (r *reference[K, E, T]) indexedValues(snap Snapshot) (set.Set[T], error) {
	committing := r.store.CommittingValues()
	held, err := r.store.Values(scopeOf(snap))
	if err != nil {
		return nil, err
	}
	return held.Add(committing...), nil
}

func (r *reference[K, E, T]) heldTarget(
	ctx context.Context,
	snap Snapshot,
	target Target,
) (bool, error) {
	if err := r.store.Wait(ctx); err != nil {
		return false, err
	}
	t, ok := r.parse(target)
	if !ok || r.format(t) != target {
		return false, nil
	}
	committing := r.store.CommittingValue(t)
	held, err := r.store.HeldValues(scopeOf(snap), []T{t}, func(K) bool { return true })
	if err != nil {
		return false, err
	}
	return committing || held.Contains(t), nil
}

func (r *reference[K, E, T]) heldTargets(
	ctx context.Context,
	snap Snapshot,
	table string,
	held any,
	addText func(string),
) error {
	if err := r.store.Wait(ctx); err != nil {
		return err
	}
	values, err := r.indexedValues(snap)
	if err != nil {
		return err
	}
	if keys, ok := held.(set.Set[T]); ok {
		maps.Copy(keys, values)
		return nil
	}
	for v := range values {
		if target := r.format(v); target.Table == table {
			addText(target.Key)
		}
	}
	return nil
}

// Filter returns a Filter matching entries that hold any of targets. It sees the
// changes staged in the transaction it runs in.
func (r *reference[K, E, T]) Filter(targets ...T) Filter[K, E] {
	return indexFilter[K, E](r.store, r.holds, targets)
}

// FilterFunc returns a Filter matching entries that hold any of the targets that f
// returns when the query runs. It matches as Filter does: it probes r for the holders
// of the targets, with the changes staged against the query's snapshot and the keys
// of each commit in flight, and checks the targets of each entry that the query
// decodes.
func (r *reference[K, E, T]) FilterFunc(f func(ctx Context) ([]T, error)) Filter[K, E] {
	return indexFilterFunc[K, E, T](r, f)
}

// readSide implements funcIndex.
func (r *reference[K, E, T]) readSide() indexStore[K, T] { return r.store }

// holds reports whether e holds a target that in accepts.
func (r *reference[K, E, T]) holds(e E, in func(T) bool) bool {
	return slices.ContainsFunc(r.targetsOf(e), in)
}

// FilterHolding returns a Filter matching entries that hold at least one target when
// holding is true, and entries that hold none when holding is false. It sees the
// changes staged in the transaction it runs in.
func (r *reference[K, E, T]) FilterHolding(holding bool) Filter[K, E] {
	return Filter[K, E]{
		resolve: func(ctx context.Context, snap Snapshot, _ *K) (resolved[K, E], error) {
			if err := r.store.Wait(ctx); err != nil {
				return resolved[K, E]{}, err
			}
			// eval drops the keys of a commit in flight that fails.
			committing := r.store.CommittingHolding(holding)
			keys, err := r.store.Holding(scopeOf(snap), holding)
			if err != nil {
				return resolved[K, E]{}, err
			}
			if len(committing) > 0 {
				keys = lo.Uniq(append(keys, committing...))
			}
			return resolved[K, E]{keys: keyset.Hashed(keys)}, nil
		},
		eval: func(_ Context, e E, _, _ []byte) (bool, error) {
			return (len(r.targetsOf(e)) > 0) == holding, nil
		},
	}
}

// FilterAs returns a Filter on entries of type F that matches the entries whose key
// holds any of targets in the reference's table. Use it when the reference's table
// stores entries of type F, such as a Status[D] read from a table of Status[any], or
// when F's table shares its keys with the reference's table. It sees the changes staged
// in the transaction it runs in. Unlike Filter, it leaves out the commits in flight.
func (r *reference[K, E, T]) FilterAs[F Entry[K]](targets ...T) Filter[K, F] {
	captured := lo.Uniq(targets)
	in := index.AnyOf(captured)
	shared := bytes.Equal(key.Prefix[F](), key.Prefix[E]())
	return Filter[K, F]{
		resolve: func(ctx context.Context, snap Snapshot, _ *K) (resolved[K, F], error) {
			if err := r.store.Wait(ctx); err != nil {
				return resolved[K, F]{}, err
			}
			keys, err := r.store.Get(scopeOf(snap), captured...)
			if err != nil {
				return resolved[K, F]{}, err
			}
			return resolved[K, F]{
				keys: keyset.Hashed(keys),
				// The index can lag a commit, so eval reads the targets from the
				// stored entry.
				eval: func(ctx Context, f F, _, value []byte) (bool, error) {
					if !shared {
						return r.heldIn(ctx, f.GorpKey(), in)
					}
					var e E
					if err := decode(ctx.Snapshot, value, &e); err != nil {
						return false, err
					}
					return r.holds(e, in), nil
				},
			}, nil
		},
	}
}

// heldIn reports whether the entry at k in the table of r holds a target that in
// accepts. A missing entry holds none.
func (r *reference[K, E, T]) heldIn(ctx Context, k K, in func(T) bool) (bool, error) {
	reader := WrapReader[K, E](ctx.Snapshot)
	e, err := reader.Get(ctx, k)
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return r.holds(e, in), nil
}

// dependents implements registeredReference.
func (r *reference[K, E, T]) dependents(
	ctx context.Context,
	snap Snapshot,
	targets []Target,
	typed any,
) ([][]string, error) {
	if err := checkOpen(snap); err != nil {
		return nil, err
	}
	if r.store.Empty(scopeOf(snap)) {
		return nil, nil
	}
	values, positions := r.values(targets, typed)
	keys, err := probeEach(ctx, r.store, snap, values)
	if err != nil || keys == nil {
		return nil, err
	}
	out := make([][]string, len(targets))
	formatted := make(map[K]string)
	for j, held := range keys {
		if len(held) == 0 {
			continue
		}
		texts := make([]string, len(held))
		for i, k := range held {
			text, ok := formatted[k]
			if !ok {
				text = FormatKey(k)
				formatted[k] = text
			}
			texts[i] = text
		}
		if positions != nil {
			j = positions[j]
		}
		out[j] = texts
	}
	return out, nil
}

// dependentsOf implements registeredReference.
func (r *reference[K, E, T]) dependentsOf(
	ctx context.Context,
	snap Snapshot,
	target Target,
) ([]string, error) {
	if err := checkOpen(snap); err != nil {
		return nil, err
	}
	if r.store.Empty(scopeOf(snap)) {
		return nil, nil
	}
	t, ok := r.parse(target)
	if !ok {
		return nil, nil
	}
	if err := r.store.Wait(ctx); err != nil {
		return nil, err
	}
	keys, err := r.store.GetEach(scopeOf(snap), []T{t})
	if err != nil || keys == nil {
		return nil, err
	}
	out := make([]string, len(keys[0]))
	for i, k := range keys[0] {
		out[i] = FormatKey(k)
	}
	slices.Sort(out)
	return out, nil
}

// values returns the values of targets that the reference can hold, and the position
// in targets of each, or nil positions when every target is a value. It reads typed
// when it holds values of type T.
func (r *reference[K, E, T]) values(targets []Target, typed any) ([]T, []int) {
	if vs, ok := typed.([]T); ok {
		return vs, nil
	}
	values := make([]T, 0, len(targets))
	positions := make([]int, 0, len(targets))
	for i, target := range targets {
		if t, ok := r.parse(target); ok {
			values = append(values, t)
			positions = append(positions, i)
		}
	}
	return values, positions
}

func (r *reference[K, E, T]) referenceID() ReferenceID {
	return ReferenceID{Table: r.owner, Name: r.name}
}

func (r *reference[K, E, T]) index() int               { return r.position }
func (r *reference[K, E, T]) onDeletePolicy() OnDelete { return r.onDelete }
func (r *reference[K, E, T]) linkKind() LinkKind       { return r.kind }
func (r *reference[K, E, T]) referenceTag() uint8      { return r.tag }
func (r *reference[K, E, T]) ownerReference() bool     { return r.isOwner }
func (r *reference[K, E, T]) targetTables() []string   { return r.tables }

// check implements Reference.
func (r *reference[K, E, T]) check(
	ctx context.Context,
	tx Tx,
	t *Table[K, E],
	e E,
	relations bool,
) (bool, error) {
	k, held := e.GorpKey(), r.targetsOf(e)
	state := tx.txIdentity()
	checksOwner := r.kind == Use && !t.anyOwner && !state.migrating
	movesOwner := r.isOwner && !state.migrating
	if movesOwner || checksOwner {
		// Until the index loads, a stored target looks like one that this write adds.
		// After a failed load it still does, so the write checks each target.
		if err := r.store.Wait(ctx); err != nil && ctx.Err() != nil {
			return false, err
		}
	}
	stored, known := r.store.Held(scopeOf(tx), k)
	current := r.store.Current(scopeOf(tx), k, held)
	var (
		added []T
		// An entry can hold one target many times.
		checked = make(set.Set[T])
	)
	for i, v := range held {
		if current || (known && indexedAt(stored, i, v)) || checked.Contains(v) {
			continue
		}
		if err := r.checkExists(ctx, tx, t, e, v); err != nil {
			return false, err
		}
		checked.Add(v)
		if checksOwner {
			added = append(added, v)
		}
	}
	if err := r.checkOwners(ctx, tx, t, e, added); err != nil {
		return false, err
	}
	if movesOwner && r.changesOwner(scopeOf(tx), k, stored, held) {
		state.moved = append(state.moved, NewTarget(t.name, k))
	}
	if err := r.checkTargets(ctx, tx, e, held); err != nil {
		return false, err
	}
	if relations {
		if err := r.checkRelations(ctx, tx, t, e); err != nil {
			return false, err
		}
	}
	return current, nil
}

// checkTargets runs KeyReferenceConfig.Check on each of held, the targets of e.
func (r *reference[K, E, T]) checkTargets(
	ctx context.Context,
	tx Tx,
	e E,
	held []T,
) error {
	if r.checkTarget == nil {
		return nil
	}
	for _, v := range held {
		if err := r.checkTarget(ctx, tx, e, v); err != nil {
			if _, pathed := errors.AsType[validate.PathError](err); pathed {
				return err
			}
			return r.atTarget(e, v, err)
		}
	}
	return nil
}

// checkExists returns an error when the target v of e is not a key that a table of
// the reference holds. A Weak reference needs only an issued key.
func (r *reference[K, E, T]) checkExists(
	ctx context.Context,
	tx Tx,
	t *Table[K, E],
	e E,
	v T,
) error {
	target := r.format(v)
	if r.textKeys && !slices.Contains(r.tables, target.Table) {
		return r.targetErr(
			e,
			v,
			"%s cannot reference %s %s",
			t.name,
			target.Table,
			target.Key,
		)
	}
	table, err := t.db.registry.table(target.Table)
	if err != nil {
		return err
	}
	if r.textKeys && !table.canonical(target.Key) {
		return r.targetErr(
			e,
			v,
			"%q is not a key of %s",
			target.Key,
			target.Table,
		)
	}
	if r.onDelete == Weak {
		issued, err := table.issued(target.Key)
		if err != nil {
			return err
		}
		if !issued {
			return r.targetErr(
				e,
				v,
				"%s %s was never issued",
				target.Table,
				target.Key,
			)
		}
		return nil
	}
	ok, err := table.exists(ctx, tx, target.Key)
	if err != nil {
		return err
	}
	if !ok {
		return r.targetErr(
			e,
			v,
			"%s %s does not exist",
			target.Table,
			target.Key,
		)
	}
	return nil
}

func (r *reference[K, E, T]) checkRelations(
	ctx context.Context,
	tx Tx,
	t *Table[K, E],
	e E,
) error {
	if r.unique {
		if err := r.checkUnique(ctx, tx, t.name, e, r.targetsOf(e)); err != nil {
			return err
		}
	}
	if r.acyclic {
		return r.checkAcyclic(ctx, tx, t, e)
	}
	return nil
}

// targetErr returns a validation error from format and args at the place in e that
// holds target.
func (r *reference[K, E, T]) targetErr(
	e E,
	target T,
	format string,
	args ...any,
) error {
	return r.atTarget(e, target, errors.Wrapf(validate.ErrValidation, format, args...))
}

// atTarget returns err at the path that Locate returns for target, or at the name of
// the reference when it has no Locate. It returns an error that is no validation error
// when Locate finds no place in e that holds target.
func (r *reference[K, E, T]) atTarget(e E, target T, err error) error {
	if r.locate == nil {
		return validate.PathedError(err, r.name)
	}
	path := r.locate(e, target)
	if path == nil {
		t := r.format(target)
		return errors.Newf(
			"reference %s found no place that holds %s %s",
			r.name,
			t.Table,
			t.Key,
		)
	}
	return validate.PathedError(err, path...)
}

// indexedAt reports whether stored holds v, the target at position i of an entry. An
// edit keeps most targets at their positions, or one away after an insert or a removal,
// so it scans stored only for the targets that moved further.
func indexedAt[T comparable](stored []T, i int, v T) bool {
	for _, at := range [3]int{i, i + 1, i - 1} {
		if at >= 0 && at < len(stored) && stored[at] == v {
			return true
		}
	}
	return slices.Contains(stored, v)
}

func (r *reference[K, E, T]) checkUnique(
	ctx context.Context,
	tx Tx,
	table string,
	e E,
	held []T,
) error {
	self := e.GorpKey()
	for _, v := range held {
		holders, err := probe(ctx, r.store, tx, []T{v})
		if err != nil {
			return err
		}
		for _, h := range holders {
			if h != self {
				target := r.format(v)
				return r.targetErr(
					e,
					v,
					"%s %s already references %s %s",
					table,
					FormatKey(h),
					target.Table,
					target.Key,
				)
			}
		}
	}
	return nil
}

// checkAcyclic walks the chain of targets in t from e and fails if the chain reaches
// e.
func (r *reference[K, E, T]) checkAcyclic(
	ctx context.Context,
	tx Tx,
	t *Table[K, E],
	e E,
) error {
	self := Target{Table: t.name, Key: FormatKey(e.GorpKey())}
	visited := set.New[Target]()
	frontier := r.targets(e)
	for len(frontier) > 0 {
		next := frontier[len(frontier)-1]
		frontier = frontier[:len(frontier)-1]
		if visited.Contains(next) || next.Table != t.name {
			continue
		}
		if next == self {
			return r.fieldErr("%s %s would form a cycle", t.name, self.Key)
		}
		visited.Add(next)
		pk, err := key.Parse[K](next.Key)
		if err != nil {
			return err
		}
		var parent E
		err = t.NewRetrieve().Where(MatchKeys[K, E](pk)).Entry(&parent).Exec(ctx, tx)
		if errors.Is(err, query.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		frontier = append(frontier, r.targets(parent)...)
	}
	return nil
}
