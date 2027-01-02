// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

const takenTableName = "replication_taken"

// openTaken opens the table that holds the newest order of each policy that this Core
// did. An entry goes with its link.
func openTaken(
	ctx context.Context,
	db *gorp.DB,
	ins alamos.Instrumentation,
) (*gorp.Table[PolicyKey, *Taken], error) {
	return gorp.OpenTable(ctx, gorp.TableConfig[PolicyKey, *Taken]{
		DB:              db,
		Name:            takenTableName,
		Instrumentation: ins,
		References: []gorp.Reference[PolicyKey, *Taken]{
			gorp.NewKeyReference(
				gorp.KeyReferenceConfig[PolicyKey, *Taken, link.Key]{
					Name:     "link",
					Table:    string(resource.TypeCoreLink),
					OnDelete: gorp.Cascade,
					Kind:     gorp.Use,
					Targets:  func(t *Taken) []link.Key { return []link.Key{t.Link} },
				},
			),
		},
	})
}

// Orders are all that the Core at the other end of a link asks of this one.
type Orders struct {
	// Link is the link of the Core that asks.
	Link link.Key
	// Orders holds one order for each policy of that Core, and for each that it
	// deleted.
	Orders []Order
	// Allow reports whether that Core can have a rule, with the samples that it copies.
	// Take refuses an order whose rule it cannot have.
	Allow func(Rule) (bool, error)
}

// Take makes the rules of the link follow the orders. It does all of them in one
// transaction, so a target can go from one policy to another. An order that is not
// newer than the last one of its policy only adds the parts that were missing, so a
// rule that a person deleted stays deleted until its policy is saved again. A refused
// order changes nothing, and its answer says why.
//
// Take returns one answer for each order, in their sequence, and after them one for
// each rule of the link that no order names. It returns an error wrapping
// validate.ErrValidation when two orders name one policy.
func (w Writer) Take(ctx context.Context, orders Orders) ([]Answer, error) {
	t, err := w.newTaking(ctx, orders)
	if err != nil {
		return nil, err
	}
	for i, o := range orders.Orders {
		if err := t.judge(ctx, i, o); err != nil {
			return nil, err
		}
	}
	t.settle()
	if err := t.save(ctx); err != nil {
		return nil, err
	}
	return t.answers, nil
}

// change is an order that Take does, unless it collides with another rule.
type change struct {
	answer  int
	rule    Rule
	missing []resource.ID
}

// taking is one call of Take.
type taking struct {
	Orders
	w Writer
	// rules holds the stored rules of the link that stay as they are.
	rules map[PolicyKey]Rule
	// stored holds each stored rule of the link.
	stored  map[PolicyKey]Rule
	taken   map[PolicyKey]Taken
	changes []change
	// removed holds the keys of the rules to delete.
	removed []Key
	// noted holds the orders to remember.
	noted   []*Taken
	answers []Answer
}

func (w Writer) newTaking(ctx context.Context, orders Orders) (*taking, error) {
	keys := lo.Map(orders.Orders, func(o Order, _ int) PolicyKey { return o.Policy })
	if len(set.New(keys...)) != len(keys) {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must name each policy once"), "orders",
		)
	}
	rules, err := w.svc.rulesOf(ctx, w.tx, orders.Link)
	if err != nil {
		return nil, err
	}
	taken, err := existing[PolicyKey, Taken](ctx, w.tx, keys)
	if err != nil {
		return nil, err
	}
	byPolicy := func(r Rule) (PolicyKey, Rule) { return r.Policy, r }
	t := &taking{
		Orders:  orders,
		w:       w,
		rules:   lo.SliceToMap(rules, byPolicy),
		stored:  lo.SliceToMap(rules, byPolicy),
		taken:   lo.KeyBy(taken, func(t Taken) PolicyKey { return t.Policy }),
		answers: make([]Answer, len(keys)),
	}
	named := set.New(keys...)
	for _, r := range rules {
		if !named.Contains(r.Policy) {
			t.answers = append(t.answers, Answer{
				Policy: r.Policy, Result: Result{Variant: UnlistedResult{}},
			})
		}
	}
	return t, nil
}

// refusedFor returns the answer to an order of a policy that the link with key old has.
func refusedFor(
	ctx context.Context,
	snap gorp.Snapshot,
	old link.Key,
) (ResultVariant, error) {
	var l *link.Link
	if err := gorp.NewRetrieve[link.Key, *link.Link]().
		Where(gorp.MatchKeys[link.Key, *link.Link](old)).
		Entry(&l).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	name := strconv.Quote(l.Name)
	return RefusedResult{Reason: "That Core already copies for this policy over " +
		"another link, " + name + ". Delete " + name + " there to use this one."}, nil
}

// judge works out the answer to o, the order with index i, as if no other rule had its
// targets.
func (t *taking) judge(ctx context.Context, i int, o Order) error {
	r, err := t.follow(ctx, i, o)
	if errors.Is(err, validate.ErrValidation) {
		r, err = RefusedResult{
			Reason: errors.MessageWithout(err, validate.ErrValidation),
		}, nil
	}
	t.answers[i] = Answer{Policy: o.Policy, Result: Result{Variant: r}}
	return err
}

// follow notes what the order o with index i changes, and returns the answer to it. A
// validation error refuses the order.
func (t *taking) follow(ctx context.Context, i int, o Order) (ResultVariant, error) {
	last, isKnown := t.taken[o.Policy]
	if isKnown && last.Link != t.Link {
		return refusedFor(ctx, t.w.tx, last.Link)
	}
	if isKnown && last.Saved > o.Saved {
		return NewerResult{}, nil
	}
	isNew := !isKnown || last.Saved < o.Saved
	stored, hasRule := t.stored[o.Policy]
	if o.Rule == nil || (!isNew && !hasRule) {
		if isNew {
			t.noted = append(
				t.noted,
				&Taken{Policy: o.Policy, Link: t.Link, Saved: o.Saved},
			)
			if hasRule {
				t.removed = append(t.removed, stored.Key)
				delete(t.rules, o.Policy)
			}
		}
		return StoppedResult{}, nil
	}
	c, err := t.newChange(ctx, i, o, stored)
	if err != nil {
		return nil, err
	}
	follows := FollowsResult{Missing: c.missing}
	// A part that was missing can be back.
	if !isNew && slices.Equal(c.rule.Targets, stored.Targets) &&
		slices.Equal(c.rule.Except, stored.Except) {
		return follows, nil
	}
	if allowed, err := t.Allow(c.rule); err != nil {
		return nil, err
	} else if !allowed {
		return RefusedResult{
			Reason: "The user of the link may not make these copies. It needs " +
				"`create` and `update` on replication rules, and `retrieve` on the " +
				"samples.",
		}, nil
	}
	if err = t.w.svc.check(
		ctx, t.w.tx, c.rule, c.accepts(stored)...,
	); err != nil {
		return nil, err
	}
	t.changes = append(t.changes, c)
	delete(t.rules, o.Policy)
	return follows, nil
}

// accepts returns the rules whose parts the check of c takes as they are: stored, the
// rule whose place c takes, and c itself when a part is missing. What is left of it can
// name nothing to copy, or leave out a part of a target that is gone.
func (c change) accepts(stored Rule) []Rule {
	var rules []Rule
	if stored.Key != uuid.Nil() {
		rules = append(rules, stored)
	}
	if len(c.missing) > 0 {
		rules = append(rules, Rule{Except: c.rule.Except})
	}
	return rules
}

// newChange returns the rule that o asks for, without the parts that this Core does not
// have. stored is the rule whose place it takes, if any.
func (t *taking) newChange(
	ctx context.Context,
	i int,
	o Order,
	stored Rule,
) (change, error) {
	c := change{answer: i, rule: Rule{
		Key:        stored.Key,
		Link:       t.Link,
		Policy:     o.Policy,
		Everything: o.Rule.Everything,
		Samples:    o.Rule.Samples,
	}}
	if c.rule.Key == uuid.Nil() {
		c.rule.Key = uuid.New()
	}
	if err := CheckParts(o.Rule.Targets, o.Rule.Except); err != nil {
		return change{}, err
	}
	parts, err := partsOf(
		ctx, t.w.tx, slices.Concat(o.Rule.Targets, o.Rule.Except)...,
	)
	if err != nil {
		return change{}, err
	}
	known := func(ids []resource.ID) []resource.ID {
		has, hasNot := lo.FilterReject(ids, func(id resource.ID, _ int) bool {
			_, ok := parts[id]
			return ok
		})
		c.missing = append(c.missing, hasNot...)
		return has
	}
	c.rule.Targets, c.rule.Except = known(o.Rule.Targets), known(o.Rule.Except)
	return c, nil
}

// settle refuses each change whose target another rule has. The stored rule of a
// refused change stays, which can take a target from a change that had none against it.
func (t *taking) settle() {
	for {
		holders := make(set.Set[resource.ID])
		for _, r := range t.rules {
			holders.Add(holds(r)...)
		}
		var clash resource.ID
		i := slices.IndexFunc(t.changes, func(c change) (clashes bool) {
			has := holds(c.rule)
			if clash, clashes = lo.Find(has, holders.Contains); clashes {
				return true
			}
			holders.Add(has...)
			return false
		})
		if i < 0 {
			break
		}
		c := t.changes[i]
		t.changes = slices.Delete(t.changes, i, i+1)
		t.answers[c.answer].Result = Result{Variant: RefusedResult{
			Reason: pathIn(*t.Orders.Orders[c.answer].Rule, clash) +
				": another policy of this link already copies this part",
		}}
		if r, ok := t.stored[c.rule.Policy]; ok {
			t.rules[c.rule.Policy] = r
		}
	}
	for _, c := range t.changes {
		t.noted = append(t.noted, &Taken{
			Policy: c.rule.Policy, Link: t.Link, Saved: t.Orders.Orders[c.answer].Saved,
		})
	}
}

// pathIn returns the path in r of the part that holds returned as id.
func pathIn(r OrderRule, id resource.ID) string {
	if id.IsZero() {
		return "everything"
	}
	return "targets." + strconv.Itoa(slices.Index(r.Targets, id))
}

// holds returns what at most one rule of a link can have. The zero ID stands for
// everything.
func holds(r Rule) []resource.ID {
	if r.Everything {
		return append(slices.Clone(r.Targets), resource.ID{})
	}
	return r.Targets
}

func (t *taking) save(ctx context.Context) error {
	if err := t.w.Delete(ctx, t.removed...); err != nil {
		return err
	}
	for _, c := range t.changes {
		if err := t.w.svc.table.NewCreate().
			Entry(&c.rule).
			Exec(ctx, t.w.tx); err != nil {
			return err
		}
		t.w.dispatcher.Attach(
			t.w.tx, c.rule.Key, NewCreateAction(CreatePayload{Rule: c.rule}),
		)
	}
	if len(t.noted) == 0 {
		return nil
	}
	return t.w.svc.taken.NewCreate().Entries(&t.noted).Exec(ctx, t.w.tx)
}
