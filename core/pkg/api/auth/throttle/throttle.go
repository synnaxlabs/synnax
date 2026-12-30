// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package throttle slows down repeated failed password checks. It holds the answer of a
// failed check and never refuses one, so nobody can keep a person with the correct
// password out.
package throttle

import (
	"cmp"
	"context"
	"hash/maphash"
	"net/netip"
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
	// freeUsername and freeAddress are the failures that cost no delay. Many people can
	// share one address behind a proxy or a NAT, so an address gets more.
	freeUsername, freeAddress = 3, 20
	// firstDelay is the delay of the first failure past the free ones. Each later one
	// doubles it, up to maxDelay.
	firstDelay = time.Second
	// maxDelay stays under the 5 second read timeout of the Python client, which sends
	// a request that times out again.
	maxDelay = 4 * time.Second
	// memory is how long a failure counts after the last one.
	memory = 15 * time.Minute
)

// Config is the configuration for a [Throttle].
type Config struct {
	// Clock tells the time and runs the delays.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
	// Counters is how many failure counts the Throttle keeps for usernames, and again
	// for addresses. Two names that hash to one counter share its count.
	//
	// [OPTIONAL] - Defaults to 8192, which takes 512 KiB in total.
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

// Throttle counts failed password checks by username and by address. It is safe for
// concurrent use.
type Throttle struct {
	clock xtime.Clock
	seed  maphash.Seed
	mu    sync.Mutex
	// usernames and addresses never grow, so a flood of names costs no memory.
	usernames, addresses []counter
}

// New returns a Throttle with no failures.
func New(cfgs ...Config) (*Throttle, error) {
	cfg, err := config.New(Config{Clock: xtime.Real, Counters: 1 << 13}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Throttle{
		clock:     cfg.Clock,
		seed:      maphash.MakeSeed(),
		usernames: make([]counter, cfg.Counters),
		addresses: make([]counter, cfg.Counters),
	}, nil
}

// Check runs check, a check of the password of username, and returns its error. When
// the error is [auth.ErrInvalidCredentials], Check first waits until the delay that the
// failures of the username and of the remote address of ctx earned has passed since the
// call, or until ctx ends. A check that succeeds returns at once and clears the
// failures of the username. Whether the username exists changes nothing.
func (t *Throttle) Check(
	ctx freighter.Context,
	username string,
	check func() error,
) error {
	start := t.clock.Now()
	// a name that the fold refuses matches only itself
	name := t.of(t.usernames, cmp.Or(password.FoldUsername(username), username))
	err := check()
	if err == nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		*name = counter{}
		return nil
	}
	if errors.Is(err, auth.ErrInvalidCredentials) {
		t.wait(ctx, start.Add(t.fail(name, string(ctx.Remote))))
	}
	return err
}

func (t *Throttle) of(counters []counter, name string) *counter {
	return &counters[maphash.String(t.seed, name)%uint64(len(counters))]
}

func (t *Throttle) fail(name *counter, remote string) time.Duration {
	now := t.clock.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	delay := name.add(now, freeUsername)
	if network, ok := networkOf(remote); ok {
		delay = max(delay, t.of(t.addresses, network).add(now, freeAddress))
	}
	return delay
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

func (t *Throttle) wait(ctx context.Context, until time.Time) {
	if !until.After(t.clock.Now()) {
		return
	}
	done := make(chan struct{})
	timer := t.clock.RunAt(until, func() { close(done) })
	defer timer.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
