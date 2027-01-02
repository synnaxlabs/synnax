// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// deliverInterval is the wait between two deliveries to one Core with no change
	// here. Something can have changed there: a part came back, or the user of the link
	// got a right.
	deliverInterval = time.Minute
	// retryInterval is the wait after the first failed delivery. The wait after each
	// further one doubles from there to deliverInterval.
	retryInterval = time.Second
	// statusPrefix starts the key of each status of this package. The key of the link
	// follows.
	statusPrefix = "replication_policies:"
	takePath     = "/api/v1/link/replication/take"
)

// Run brings the policies to each linked Core until ctx ends: at each connection, after
// each change, and once a minute. A slow Core holds up no other one. At most one Run
// can go on at a time.
func (s *Service) Run(ctx context.Context) error {
	retries, err := s.newWaits(retryInterval, deliverInterval)
	if err != nil {
		return err
	}
	changed := make(chan struct{}, 1)
	defer s.cfg.DB.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
		if s.changesDelivery(c) {
			wake(changed)
		}
	})()
	running := couriers{byLink: make(map[link.Key]*courier)}
	defer s.cfg.Link.Connected().OnChange(func(_ context.Context, key link.Key) {
		running.wake(key)
	})()
	defer running.stop(nil)
	for {
		if err = s.follow(ctx, &running); err == nil {
			retries.Reset()
			select {
			case <-ctx.Done():
				return nil
			case <-changed:
			}
			continue
		}
		if ctx.Err() == nil {
			s.cfg.L.Error("failed to follow the links", zap.Error(err))
		}
		if !retries.WaitOr(ctx, changed) {
			return nil
		}
	}
}

// newWaits returns waits that double from first to longest.
func (s *Service) newWaits(first, longest time.Duration) (breaker.Breaker, error) {
	return breaker.NewBreaker(breaker.Config{
		BaseInterval: first,
		MaxInterval:  longest,
		Scale:        2,
		MaxRetries:   breaker.InfiniteRetries,
		Clock:        s.cfg.Clock,
	})
}

// changesDelivery reports whether c changed a policy or a link.
func (s *Service) changesDelivery(c gorp.Commit) bool {
	for range s.Changes(c) {
		return true
	}
	for range s.cfg.Link.Changes(c) {
		return true
	}
	return false
}

// wake makes the reader of c go on, once for many calls.
func wake(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// couriers holds the courier of each link.
type couriers struct {
	mu     sync.Mutex
	byLink map[link.Key]*courier
}

// wake makes the courier of the link with key deliver now.
func (cs *couriers) wake(key link.Key) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if c, ok := cs.byLink[key]; ok {
		wake(c.changed)
	}
}

// stop ends each courier whose link is not in keep.
func (cs *couriers) stop(keep set.Set[link.Key]) {
	cs.mu.Lock()
	ended := lo.OmitByKeys(cs.byLink, keep.Slice())
	for key := range ended {
		delete(cs.byLink, key)
	}
	cs.mu.Unlock()
	for _, c := range ended {
		if err := c.Close(); err != nil {
			c.svc.cfg.L.Error("failed to deliver policies", zap.Error(err))
		}
	}
}

// follow makes running hold one courier for each link, and makes each of them deliver.
// It deletes the status of every other link.
func (s *Service) follow(ctx context.Context, running *couriers) error {
	var links []link.Link
	if err := s.cfg.Link.NewRetrieve().
		Entries(&links).
		Exec(ctx, s.cfg.DB); err != nil {
		return err
	}
	keep := set.New(
		lo.Map(links, func(l link.Link, _ int) link.Key { return l.Key })...,
	)
	running.stop(keep)
	for key := range keep {
		running.mu.Lock()
		c, ok := running.byLink[key]
		running.mu.Unlock()
		if ok {
			wake(c.changed)
			continue
		}
		c, err := s.start(ctx, key)
		if err != nil {
			return err
		}
		running.mu.Lock()
		running.byLink[key] = c
		running.mu.Unlock()
	}
	return s.deleteStatuses(ctx, keep)
}

// deleteStatuses deletes the status of each link that keep does not hold.
func (s *Service) deleteStatuses(ctx context.Context, keep set.Set[link.Key]) error {
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var stored []status.Status[Details]
		if err := s.cfg.Status.NewRetrieve[Details]().
			WherePrefix(statusPrefix).
			Entries(&stored).
			Exec(ctx, tx); err != nil {
			return err
		}
		w := s.cfg.Status.NewWriter(tx)
		for _, st := range stored {
			if keep.Contains(st.Details.Link) {
				continue
			}
			if err := w.Delete(ctx, st.Key); err != nil {
				return err
			}
		}
		return nil
	})
}

// courier brings the policies to the Core that one link leads to.
type courier struct {
	io.Closer
	svc  *Service
	link link.Key
	// changed holds a value when a policy or a link changed, or the link connected,
	// since the last delivery.
	changed chan struct{}
	core    *remote.Core
	// got holds the time of the save of each policy that the other Core answered.
	got map[Key]telem.TimeStamp
	// shown is what the stored status says, or nil when this courier stored none.
	shown *shown
}

func (s *Service) start(ctx context.Context, key link.Key) (*courier, error) {
	c := &courier{
		svc:     s,
		link:    key,
		changed: make(chan struct{}, 1),
		core:    remote.NewCore(s.cfg.Link, key),
		got:     make(map[Key]telem.TimeStamp),
	}
	retries, err := s.newWaits(retryInterval, deliverInterval)
	if err != nil {
		return nil, err
	}
	rests, err := s.newWaits(deliverInterval, deliverInterval)
	if err != nil {
		return nil, err
	}
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(s.cfg.Instrumentation),
	)
	sCtx.Go(func(ctx context.Context) error {
		defer c.core.Close()
		for {
			waits := &rests
			if err := c.deliver(ctx); err != nil {
				waits = &retries
			} else {
				retries.Reset()
			}
			if !waits.WaitOr(ctx, c.changed) {
				return nil
			}
		}
	}, signal.WithRetryOnPanic())
	c.Closer = signal.NewHardShutdown(sCtx, cancel)
	return c, nil
}

// TakeRequest is what a Core sends to a linked one, which makes the copies.
type TakeRequest struct {
	// Core is the cluster key of the Core that the orders are for.
	Core uuid.UUID `json:"core"`
	// Orders holds one order for each policy of the Core that sends them, and for each
	// that it deleted.
	Orders []replication.Order `json:"orders"`
}

// TakeResponse is a response to a TakeRequest.
type TakeResponse struct {
	// Answers are as replication.Writer.Take returns them.
	Answers []replication.Answer `json:"answers"`
}

// deliver sends the policies to the other Core and shows its answers. It returns an
// error when that Core did not get them.
func (c *courier) deliver(ctx context.Context) error {
	id, err := c.core.Identity(ctx)
	there := id.ClusterKey
	links, readErr := c.links(ctx)
	if readErr != nil {
		return c.fail(ctx, readErr)
	}
	l, ok := links[c.link]
	if !ok {
		// Run ends the courier.
		return nil
	}
	if err != nil {
		there = l.core
	}
	if there == c.svc.cfg.ClusterKey || slices.ContainsFunc(
		lo.Values(links), func(o reached) bool {
			return there != uuid.Nil() && o.core == there &&
				o.Key.Compare(c.link) < 0
		},
	) {
		// Of several links to one Core, the one with the lowest key has the policies.
		return c.fail(ctx, c.show(ctx, nil))
	}
	var orders []replication.Order
	if readErr = c.svc.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		orders, readErr = c.svc.Orders(ctx, snap, there)
		return readErr
	}); readErr != nil {
		return c.fail(ctx, readErr)
	}
	var res TakeResponse
	if err == nil {
		if res, err = c.core.Send[TakeRequest, TakeResponse](
			ctx, takePath, TakeRequest{Core: there, Orders: orders},
		); err == nil {
			clear(c.got)
			for _, o := range orders {
				c.got[o.Policy] = o.Saved
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if showErr := c.show(
		ctx, c.describe(l.Link, orders, res.Answers, err),
	); showErr != nil {
		return c.fail(ctx, showErr)
	}
	return err
}

// fail logs an error of this Core, and returns it.
func (c *courier) fail(ctx context.Context, err error) error {
	if err != nil && ctx.Err() == nil {
		c.svc.cfg.L.Error(
			"failed to deliver policies", zap.Stringer("link", c.link), zap.Error(err),
		)
	}
	return err
}

// reached is a link and the cluster key of the Core that it led to at its last contact,
// or the zero key before the first one.
type reached struct {
	link.Link
	core uuid.UUID
}

// links returns each link of this Core.
func (c *courier) links(ctx context.Context) (map[link.Key]reached, error) {
	var (
		cfg    = c.svc.cfg
		links  []link.Link
		byLink map[link.Key]reached
	)
	err := cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := cfg.Link.NewRetrieve().Entries(&links).Exec(ctx, snap); err != nil {
			return err
		}
		statuses, err := cfg.Status.Join[link.StatusDetails](ctx, snap, lo.Map(
			links, func(l link.Link, _ int) resource.ID { return l.ResourceID() },
		))
		if err != nil {
			return err
		}
		byLink = make(map[link.Key]reached, len(links))
		for i, l := range links {
			r := reached{Link: l}
			if st := statuses[i]; st != nil {
				r.core = lo.FromPtr(st.Details.Cluster)
			}
			byLink[l.Key] = r
		}
		return nil
	})
	return byLink, err
}

// shown is what a status says, without its time.
type shown struct {
	name, message, description string
	variant                    status.Variant
	details                    Details
}

// show stores s as the status of the link when it says something new, or deletes the
// stored one when s is nil.
func (c *courier) show(ctx context.Context, s *shown) error {
	if s != nil && reflect.DeepEqual(s, c.shown) {
		return nil
	}
	key := statusPrefix + c.link.String()
	if err := c.svc.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		if s == nil {
			var stored status.Status[Details]
			if err := c.svc.cfg.Status.NewRetrieve[Details]().
				Where(status.MatchKeys[Details](key)).
				Entry(&stored).
				Exec(ctx, tx); err != nil {
				return errors.Skip(err, query.ErrNotFound)
			}
			return c.svc.cfg.Status.NewWriter(tx).Delete(ctx, key)
		}
		return c.svc.cfg.Status.NewWriter(tx).Set(ctx, &status.Status[Details]{
			Key:         key,
			Name:        s.name,
			Variant:     s.variant,
			Message:     s.message,
			Description: s.description,
			Time:        telem.NewTimeStamp(c.svc.cfg.Clock.Now()),
			Details:     s.details,
		})
	}); err != nil {
		return err
	}
	c.shown = s
	return nil
}

// describe returns what a person sees of a delivery of orders over l, which gave
// answers or failed with err. It returns nil when no policy copies anything from that
// Core and nothing needs a person.
func (c *courier) describe(
	l link.Link,
	orders []replication.Order,
	answers []replication.Answer,
	err error,
) *shown {
	copies := lo.Filter(orders, func(o replication.Order, _ int) bool {
		return o.Rule != nil
	})
	s := &shown{
		name:    l.Name,
		variant: status.VariantSuccess,
		message: "Follows the policies",
		details: Details{Link: l.Key},
	}
	if err != nil {
		waiting := lo.CountBy(copies, func(o replication.Order) bool {
			saved, ok := c.got[o.Policy]
			return !ok || saved != o.Saved
		})
		if waiting == 0 {
			// That Core goes on with what it got, and the status of the link tells why
			// it does not answer.
			return lo.Ternary(len(copies) == 0, nil, lo.CoalesceOrEmpty(c.shown, s))
		}
		s.details.Waiting = uint32(waiting)
		s.variant = status.VariantWarning
		s.message = "Not delivered yet"
		s.description = fmt.Sprintf(
			"%s waits for the link to %s: %s. This Core tries again on its own.",
			count(waiting, "policy", "policies"), l.Name, err.Error(),
		)
		if !errors.Is(err, link.ErrDown) {
			s.variant = status.VariantError
			s.description = fmt.Sprintf(
				"%s did not take %s: %s. This Core tries again on its own.",
				l.Name, count(waiting, "policy", "policies"), err.Error(),
			)
		}
		return s
	}
	p := sift(orders, answers)
	s.details.Answers = p.all
	p.explain(s, l.Name)
	return lo.Ternary(len(copies) == 0 && len(p.all) == 0, nil, s)
}

// count returns n with the word for that many.
func count(n int, one, many string) string {
	return strconv.Itoa(n) + " " + lo.Ternary(n == 1, one, many)
}

// problems are the answers of a Core that need a person.
type problems struct {
	all []replication.Answer
	// reason is that of the first refused policy.
	reason                                       string
	refused, newer, stopped, unlisted, withParts int
}

// sift returns the answers to orders that need a person.
func sift(orders []replication.Order, answers []replication.Answer) (p problems) {
	copies := make(set.Set[Key], len(orders))
	for _, o := range orders {
		if o.Rule != nil {
			copies.Add(o.Policy)
		}
	}
	for _, a := range answers {
		switch r := a.Result.Variant.(type) {
		case replication.FollowsResult:
			if len(r.Missing) == 0 {
				continue
			}
			p.withParts++
		case replication.StoppedResult:
			if !copies.Contains(a.Policy) {
				continue
			}
			p.stopped++
		case replication.NewerResult:
			p.newer++
		case replication.UnlistedResult:
			p.unlisted++
		case replication.RefusedResult:
			if p.refused == 0 {
				p.reason = r.Reason
			}
			p.refused++
		}
		p.all = append(p.all, a)
	}
	return p
}

// explain makes s tell what is wrong on the Core with name, the worst first.
func (p problems) explain(s *shown, name string) {
	if len(p.all) == 0 {
		return
	}
	s.variant = status.VariantWarning
	policies := func(n int) string { return count(n, "policy", "policies") }
	switch {
	case p.refused > 0:
		s.variant = status.VariantError
		s.message = name + " refused " + policies(p.refused)
		s.description = "Reason: " + p.reason
	case p.newer > 0:
		s.message = name + " has a later save or delete"
		s.description = "This Core has an older version of " + policies(p.newer) +
			", as after a restore from a backup. Save those that you still want, and " +
			"delete the others."
	case p.unlisted > 0:
		s.message = name + " has rules of unknown policies"
		s.description = "It follows " + policies(p.unlisted) + " that this Core does " +
			"not have, as after a restore from a backup. Delete these rules on " + name +
			", or keep them."
	case p.stopped > 0:
		s.message = "Stopped on " + name
		s.description = "A person deleted the rules of " + policies(p.stopped) +
			" there. Save them again on this Core to copy again."
	default:
		s.message = "Parts are gone on " + name
		s.description = policies(p.withParts) + " " +
			lo.Ternary(p.withParts == 1, "names", "name") + " projects, folders, or " +
			"channels that " + name + " does not have. Choose again what to copy."
	}
}
