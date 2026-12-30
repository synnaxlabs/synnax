// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package throttle slows down repeated failed password checks. It holds the answer of a
// failed check, and limits how many checks run or wait at once. It never refuses a
// check, so nobody can keep a person with the correct password out.
package throttle

import (
	"cmp"
	"context"
	"hash/maphash"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

const (
	// freeUsername and freeNetwork are the failures that cost no delay. Many people can
	// share one address behind a proxy or a NAT, so a network gets more.
	freeUsername, freeNetwork = 3, 20
	// accountLimit is how many checks of one username run or hold their answer at once
	// for one network, and networkLimit is how many do for all its usernames.
	accountLimit, networkLimit = 4, 16
	// firstDelay is the delay of the first failure past the free ones. Each later one
	// doubles it, up to maxDelay.
	firstDelay = time.Second
	// maxDelay stays under the 5 second read timeout of the Python client, which sends
	// a request that times out again.
	maxDelay = 4 * time.Second
	// maxWait is the longest wait for a place. With the 2 seconds that a check can wait
	// for a hash slot, it also stays under that timeout.
	maxWait = 2500 * time.Millisecond
	// memory is how long a failure counts after the last one.
	memory = 15 * time.Minute
)

// Config is the configuration for a [Throttle].
type Config struct {
	// Clock tells the time and runs the delays.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
	// Counters is the length of each table that the Throttle keeps: the failures and
	// the
	// places of usernames, and those of networks. Two names that hash to one entry
	// share it.
	//
	// [OPTIONAL] - Defaults to 8192, which takes 1 MiB in total.
	Counters int
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.Counters = override.Numeric(c.Counters, other.Counters)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("clock", c.Clock)
	v.Positive("counters", c.Counters)
	return v.Error()
}

type counter struct {
	failures int
	last     time.Time
}

// add counts a failure at now and returns the delay it earns.
func (c *counter) add(now time.Time, free int) time.Duration {
	if now.Sub(c.last) > memory {
		c.failures = 0
	}
	c.last = now
	c.failures++
	delay := time.Duration(0)
	for range c.failures - free {
		if delay = max(firstDelay, 2*delay); delay >= maxDelay {
			return maxDelay
		}
	}
	return delay
}

// places limits the checks that run or hold their answer at once.
type places struct {
	taken int
	// waiting holds the checks in line. A closed channel has the place.
	waiting []chan struct{}
}

// Throttle limits password checks by username and by network, and counts the failed
// ones. It is safe for concurrent use.
type Throttle struct {
	clock xtime.Clock
	seed  maphash.Seed
	mu    sync.Mutex
	// The tables never grow, so a flood of names costs no memory.
	usernames, networks          []counter
	accountPlaces, networkPlaces []places
}

// New returns a Throttle with no failures.
func New(cfgs ...Config) (*Throttle, error) {
	cfg, err := config.New(Config{Clock: xtime.Real, Counters: 1 << 13}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Throttle{
		clock:         cfg.Clock,
		seed:          maphash.MakeSeed(),
		usernames:     make([]counter, cfg.Counters),
		networks:      make([]counter, cfg.Counters),
		accountPlaces: make([]places, cfg.Counters),
		networkPlaces: make([]places, cfg.Counters),
	}, nil
}

// Check runs check, a check of the password of username, and returns its error. First
// it takes a place of the username on the remote network of ctx, and one of the
// network. With no free place, Check waits for one for up to 2.5 seconds since the
// call, and then runs check without it, so a correct password always gets its answer.
// It returns the error of ctx, and runs no check, when ctx ends in that wait.
//
// When the error is [auth.ErrInvalidCredentials], Check waits until the delay that the
// failures earned has passed since the call, or until ctx ends. The places stay taken
// for the whole delay. A check that succeeds returns at once and clears the failures of
// the username. Whether the username exists changes nothing.
func (t *Throttle) Check(
	ctx freighter.Context,
	username string,
	check func() error,
) error {
	start := t.clock.Now()
	// a name that the fold refuses matches only itself
	username = cmp.Or(password.FoldUsername(username), username)
	network, known := networkOf(string(ctx.Remote))
	leave, err := t.enter(ctx, username, network, known, start.Add(maxWait))
	if err != nil {
		return err
	}
	defer func() { leave() }()
	name := at(t, t.usernames, username)
	if err = check(); err == nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		*name = counter{}
		return nil
	}
	if !errors.Is(err, auth.ErrInvalidCredentials) {
		return err
	}
	until := start.Add(t.fail(name, network, known))
	if !until.After(t.clock.Now()) {
		return err
	}
	// the timer, and so the places, outlive a client that drops the request
	held, leaveLater := make(chan struct{}), leave
	leave = func() {}
	t.clock.RunAt(until, func() {
		leaveLater()
		close(held)
	})
	select {
	case <-held:
	case <-ctx.Done():
	}
	return err
}

// enter takes a place of username on network, then one of network when it is known. A
// check in line for its username takes no place of the network from other people. enter
// returns the function that frees the places.
func (t *Throttle) enter(
	ctx context.Context,
	username, network string,
	known bool,
	deadline time.Time,
) (leave func(), err error) {
	account := at(t, t.accountPlaces, network+" "+username)
	leaveAccount, err := t.take(ctx, account, accountLimit, deadline)
	if err != nil || !known {
		return leaveAccount, err
	}
	leaveNetwork, err := t.take(
		ctx,
		at(t, t.networkPlaces, network),
		networkLimit,
		deadline,
	)
	if err != nil {
		leaveAccount()
		return nil, err
	}
	return func() { leaveNetwork(); leaveAccount() }, nil
}

// at returns the entry of table that name hashes to.
func at[E any](t *Throttle, table []E, name string) *E {
	return &table[maphash.String(t.seed, name)%uint64(len(table))]
}

func (t *Throttle) fail(name *counter, network string, known bool) time.Duration {
	now := t.clock.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	delay := name.add(now, freeUsername)
	if known {
		delay = max(delay, at(t, t.networks, network).add(now, freeNetwork))
	}
	return delay
}

// take takes one of limit places of p, and waits for it until the deadline. It returns
// the function that frees the place, which does nothing when the deadline came first.
func (t *Throttle) take(
	ctx context.Context,
	p *places,
	limit int,
	deadline time.Time,
) (free func(), err error) {
	free = func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if len(p.waiting) == 0 {
			p.taken--
			return
		}
		// the place goes to the first in line, so taken stays the same
		close(p.waiting[0])
		p.waiting = slices.Delete(p.waiting, 0, 1)
	}
	t.mu.Lock()
	if p.taken < limit {
		p.taken++
		t.mu.Unlock()
		return free, nil
	}
	turn := make(chan struct{})
	p.waiting = append(p.waiting, turn)
	t.mu.Unlock()
	expired := make(chan struct{})
	timer := t.clock.RunAt(deadline, func() { close(expired) })
	defer timer.Stop()
	select {
	case <-turn:
	case <-expired:
	case <-ctx.Done():
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := slices.Index(p.waiting, turn); i >= 0 {
		p.waiting = slices.Delete(p.waiting, i, i+1)
		return func() {}, ctx.Err()
	}
	return free, nil
}

// networkOf returns the IPv4 address of remote, or its /64 network for IPv6, since one
// host can use every address of a /64.
func networkOf(remote string) (string, bool) {
	addr, err := netip.ParseAddrPort(remote)
	if err != nil {
		return "", false
	}
	ip := addr.Addr().Unmap().WithZone("")
	if ip.Is4() {
		return ip.String(), true
	}
	return netip.PrefixFrom(ip, 64).Masked().String(), true
}
