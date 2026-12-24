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
	// keysEnd is the first key past the keys that channels and clocks share, which is
	// the first free key.
	keysEnd  = int64(FreeKey)
	keysHalf = keysEnd / 2
	// leaseSize is the number of keys in a lease, unless one Take needs more.
	leaseSize = 256
)

var (
	// ErrClockLeaseUnbound is returned by a Take on a ClockLease that Bind has not
	// bound to a Service.
	ErrClockLeaseUnbound = errors.New("clock lease is not bound to a channel service")
	// ErrKeysHalfUsed reaches the error handler of a ClockLease once, at the first of
	// its leases that reaches half of the keys that channels and clocks share.
	ErrKeysHalfUsed = errors.New("half of the channel and clock keys are used")
	// ErrKeysUsedUp is returned by an Allocate or a Take that needs a key past the last
	// one that channels and clocks share.
	ErrKeysUsedUp = errors.New("all channel and clock keys are used")
)

// keyCounterKey returns the key of the record of the key counter of host. It has the
// name of the clock counter, which it was at first.
func keyCounterKey(host node.Key) []byte {
	return []byte(host.String() + ".distribution.channel.counter.clock")
}

// newKeyCounter returns the counter of the keys that channels and clocks share. Its
// first key is the first key above the lease of host, so no key that a Core of v0.62
// gave to a channel of host comes from it.
func newKeyCounter(
	ctx context.Context,
	db kv.ReadWriter,
	host node.Key,
) (*counter, error) {
	ctr, err := kv.NewCounter(ctx, db, keyCounterKey(host))
	if err != nil {
		return nil, err
	}
	return &counter{
		ctr:     ctr,
		floor:   int64(NewKey(host, LocalKey(math.MaxUint20))),
		max:     keysEnd - 1,
		errFull: ErrKeysUsedUp,
	}, nil
}

// ClockLeaseConfig is the configuration of a ClockLease.
type ClockLeaseConfig struct {
	// ErrorHandler gets each error that the lease survives: ErrKeysHalfUsed at the
	// first lease that reaches half of the keys, and the error of each failed lease
	// that Run takes. It must not block.
	//
	// [REQUIRED]
	ErrorHandler func(error)
}

var _ config.Config[ClockLeaseConfig] = ClockLeaseConfig{}

// Validate implements config.Config.
func (c ClockLeaseConfig) Validate() error {
	v := validate.New()
	v.NotNil("error_handler", c.ErrorHandler)
	return v.Error()
}

// Override implements config.Config.
func (c ClockLeaseConfig) Override(other ClockLeaseConfig) ClockLeaseConfig {
	c.ErrorHandler = override.Nil(c.ErrorHandler, other.ErrorHandler)
	return c
}

// ClockLease gives new clock keys from the key counter of a Service, in leases of 256
// keys, so that a Take that the keys left can serve writes nothing. Run takes the next
// lease once a Take leaves half of a lease or less. A restart loses the keys left and
// the keys of a lease that runs: at most 384. A ClockLease is safe for concurrent use.
type ClockLease struct {
	cfg  ClockLeaseConfig
	wake chan struct{}
	mu   struct {
		sync.Mutex
		svc *Service
		// spans holds the keys left, oldest first.
		spans []keySpan
		// leasing closes when the lease that runs ends. It is nil when none runs.
		leasing chan struct{}
		// warned is true once the lease reported ErrKeysHalfUsed.
		warned bool
	}
}

// keySpan holds the keys from next up to end.
type keySpan struct{ next, end Key }

// NewClockLease returns a ClockLease of cfgs. Bind it to a Service before a Take.
func NewClockLease(cfgs ...ClockLeaseConfig) (*ClockLease, error) {
	cfg, err := config.New(ClockLeaseConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &ClockLease{cfg: cfg, wake: make(chan struct{}, 1)}, nil
}

// Bind gives l the Service whose key counter it leases keys from. Call it once, when
// the Service opens.
func (l *ClockLease) Bind(svc *Service) {
	l.mu.Lock()
	l.mu.svc = svc
	l.mu.Unlock()
}

// Take returns n new clock keys. It waits only when fewer than n keys are left: it then
// takes one lease of max(256, the keys it lacks) and waits for it, or waits for the
// lease that runs. It returns ErrClockLeaseUnbound before Bind, ErrKeysUsedUp when its
// lease would pass the last key, the error of the metadata store when its lease fails,
// and the error of ctx when ctx ends during a wait.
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
			case <-running:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			l.mu.Lock()
			continue
		}
		done := l.begin()
		size := max(leaseSize, n-l.left())
		l.mu.Unlock()
		if err := l.lease(ctx, svc, done, size); err != nil {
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
		done := l.begin()
		l.mu.Unlock()
		if err := l.lease(ctx, svc, done, leaseSize); err != nil && ctx.Err() == nil {
			l.cfg.ErrorHandler(err)
		}
	}
}

// begin marks a lease as running and returns a channel that closes at its end. Hold mu.
func (l *ClockLease) begin() chan struct{} {
	done := make(chan struct{})
	l.mu.leasing = done
	return done
}

// lease adds size keys to the key counter of svc, adds them to the keys left, and
// closes done. It reports ErrKeysHalfUsed for the first lease that reaches half of the
// keys.
func (l *ClockLease) lease(
	ctx context.Context,
	svc *Service,
	done chan struct{},
	size int,
) error {
	last, err := svc.keyCounter.add(ctx, int64(size))
	l.mu.Lock()
	l.mu.leasing = nil
	warn := false
	if err == nil {
		end := Key(last + 1)
		l.mu.spans = append(l.mu.spans, keySpan{next: end - Key(size), end: end})
		warn = !l.mu.warned && last >= keysHalf
		l.mu.warned = l.mu.warned || warn
		l.signalAtHalf()
	}
	l.mu.Unlock()
	close(done)
	if warn {
		l.cfg.ErrorHandler(ErrKeysHalfUsed)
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

// draw removes the n oldest keys left and returns them. Hold mu, with at least n left.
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
