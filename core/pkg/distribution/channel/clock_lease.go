// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

const (
	// clockKeysEnd is the first key past the clock keys, which is the first free key.
	clockKeysEnd = int64(node.KeyFree) << 20
	// clockKeysHalf is the key at half of the clock keys.
	clockKeysHalf = clockKeysEnd / 2
	// leaseSize is the number of keys in a lease, unless one Take needs more.
	leaseSize = 256
)

var (
	// ErrClockLeaseUnbound is returned by a Take on a ClockLease that Bind has not
	// bound to a Service.
	ErrClockLeaseUnbound = errors.New("clock lease is not bound to a channel service")
	// ErrClockKeysHalfUsed reaches the error handler of a ClockLease when its first
	// lease reaches half of the clock keys.
	ErrClockKeysHalfUsed = errors.New("half of the clock keys are used")
	// ErrClockKeysUsedUp is returned by a Take that needs a lease past the last clock
	// key.
	ErrClockKeysUsedUp = errors.New("all clock keys are used")
)

// newClockCounter returns the counter of the clock keys of host. Its first key is the
// first key above the lease of host.
func newClockCounter(
	ctx context.Context,
	db kv.ReadWriter,
	host node.Key,
) (*counter, error) {
	key := []byte(host.String() + ".distribution.channel.counter.clock")
	ctr, err := kv.NewCounter(ctx, db, key)
	if err != nil {
		return nil, err
	}
	return &counter{
		ctr:   ctr,
		floor: int64(NewKey(host, LocalKey(math.MaxUint20))),
		max:   clockKeysEnd - 1,
		full:  ErrClockKeysUsedUp,
	}, nil
}

// ClockLeaseConfig is the configuration of a ClockLease.
type ClockLeaseConfig struct {
	// ErrorHandler gets each error that the lease survives: ErrClockKeysHalfUsed when
	// its first lease reaches half of the clock keys, and the error of each failed
	// lease
	// that Run takes. It must not block.
	//
	// [REQUIRED]
	ErrorHandler func(error)
}

var _ config.Config[ClockLeaseConfig] = ClockLeaseConfig{}

// Validate implements config.Config.
func (c ClockLeaseConfig) Validate() error {
	v := validate.New("distribution.channel.clock_lease")
	v.NotNil("error_handler", c.ErrorHandler)
	return v.Error()
}

// Override implements config.Config.
func (c ClockLeaseConfig) Override(other ClockLeaseConfig) ClockLeaseConfig {
	c.ErrorHandler = override.Nil(c.ErrorHandler, other.ErrorHandler)
	return c
}

// ClockLease gives new clock keys from the clock counter of a Service, in leases of
// 256 keys, so that a Take that the keys left can serve writes nothing. Run takes the
// next lease once a Take leaves half of a lease or less. A restart loses the keys left
// and the keys of a lease that runs: at most 384. A ClockLease is safe for concurrent
// use.
type ClockLease struct {
	cfg  ClockLeaseConfig
	wake chan struct{}
	mu   struct {
		sync.Mutex
		svc *Service
		// spans holds the keys left, oldest first.
		spans []keySpan
		// leasing is the lease that runs now, or nil.
		leasing *leaseResult
		// warned is true once the lease reported ErrClockKeysHalfUsed.
		warned bool
	}
}

// keySpan holds the keys from next up to end.
type keySpan struct{ next, end Key }

// leaseResult is the result of one lease. err is set before done closes.
type leaseResult struct {
	done chan struct{}
	err  error
}

// NewClockLease returns a ClockLease of cfgs. Bind it to a Service before a Take.
func NewClockLease(cfgs ...ClockLeaseConfig) (*ClockLease, error) {
	cfg, err := config.New(ClockLeaseConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &ClockLease{cfg: cfg, wake: make(chan struct{}, 1)}, nil
}

// Bind gives l the Service whose clock counter it leases keys from. Call it once, when
// the Service opens.
func (l *ClockLease) Bind(svc *Service) {
	l.mu.Lock()
	l.mu.svc = svc
	l.mu.Unlock()
}

// Take returns n new clock keys. It waits only when fewer than n keys are left: it then
// takes one lease of max(256, the keys it lacks) and waits for it, or waits for the
// lease that runs. It returns ErrClockLeaseUnbound before Bind, ErrClockKeysUsedUp when
// its lease would pass the last clock key, the error of the metadata store when its
// lease fails, and the error of ctx when ctx ends during a wait.
func (l *ClockLease) Take(ctx context.Context, n int) (Keys, error) {
	l.mu.Lock()
	for {
		svc := l.mu.svc
		if svc == nil {
			l.mu.Unlock()
			return nil, ErrClockLeaseUnbound
		}
		if n <= l.left() {
			keys := l.draw(n)
			l.signalAtHalf()
			l.mu.Unlock()
			return keys, nil
		}
		if running := l.mu.leasing; running != nil {
			l.mu.Unlock()
			select {
			case <-running.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			l.mu.Lock()
			continue
		}
		res := l.begin()
		size := max(leaseSize, n-l.left())
		l.mu.Unlock()
		if err := l.lease(ctx, svc, res, size); err != nil {
			return nil, err
		}
		l.mu.Lock()
	}
}

// Run takes the next lease once a Take leaves half of a lease or less, until ctx ends.
// It gives the error of a failed lease to the error handler, and tries again at the
// next Take. It returns nil when ctx ends.
func (l *ClockLease) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-l.wake:
		}
		l.mu.Lock()
		svc := l.mu.svc
		if svc == nil || l.mu.leasing != nil || l.left() > leaseSize/2 {
			l.mu.Unlock()
			continue
		}
		res := l.begin()
		l.mu.Unlock()
		if err := l.lease(ctx, svc, res, leaseSize); err != nil && ctx.Err() == nil {
			l.cfg.ErrorHandler(err)
		}
	}
}

// begin marks a lease as running and returns its result. Hold mu.
func (l *ClockLease) begin() *leaseResult {
	res := &leaseResult{done: make(chan struct{})}
	l.mu.leasing = res
	return res
}

// lease adds size keys to the clock counter of svc, adds them to the keys left, and
// ends res with the error of the write. It reports ErrClockKeysHalfUsed for the first
// lease that reaches half of the clock keys.
func (l *ClockLease) lease(
	ctx context.Context,
	svc *Service,
	res *leaseResult,
	size int,
) error {
	last, err := svc.clockCounter.add(ctx, int64(size))
	l.mu.Lock()
	l.mu.leasing = nil
	warn := false
	if err == nil {
		end := Key(last + 1)
		l.mu.spans = append(l.mu.spans, keySpan{next: end - Key(size), end: end})
		warn = !l.mu.warned && last >= clockKeysHalf
		l.mu.warned = l.mu.warned || warn
		l.signalAtHalf()
	}
	res.err = err
	l.mu.Unlock()
	close(res.done)
	if warn {
		l.cfg.ErrorHandler(ErrClockKeysHalfUsed)
	}
	return err
}

// signalAtHalf wakes Run when half of a lease or less is left. Hold mu.
func (l *ClockLease) signalAtHalf() {
	if l.left() > leaseSize/2 {
		return
	}
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// left returns the number of keys left. Hold mu.
func (l *ClockLease) left() int {
	var n int
	for _, s := range l.mu.spans {
		n += int(s.end - s.next)
	}
	return n
}

// draw removes the n oldest keys left and returns them. Hold mu, and leave at least n.
func (l *ClockLease) draw(n int) Keys {
	keys := make(Keys, 0, n)
	for len(keys) < n {
		s := &l.mu.spans[0]
		for s.next < s.end && len(keys) < n {
			keys = append(keys, s.next)
			s.next++
		}
		if s.next == s.end {
			l.mu.spans = l.mu.spans[1:]
		}
	}
	return keys
}
