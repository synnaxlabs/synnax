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
	"encoding/binary"
	"slices"
	"sync"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/query"
)

// firstOpenSuffix names the record of the value that storage held at the first open of
// a counter.
const firstOpenSuffix = ".firstOpen"

// errChannelsUsedUp is the error of an add past the largest local key.
var errChannelsUsedUp = errors.New("maximum number of channels created")

type counter struct {
	// mu makes the cap check and the add one step, and guards atFirstOpen.
	mu  sync.Mutex
	ctr *kv.AtomicInt64Counter
	// floor is the value that an add counts up from while the counter holds less.
	floor int64
	// max is the largest value that an add can reach.
	max int64
	// errFull is the error of an add past max.
	errFull error
	// atFirstOpen is the value that the counter had before the first add on its
	// storage.
	atFirstOpen int64
}

// newLocalCounter returns the counter of local keys at key. On its first open, it
// records the value that storage holds.
func newLocalCounter(
	ctx context.Context,
	db kv.ReadWriter,
	key []byte,
) (*counter, error) {
	ctr, err := kv.NewCounter(ctx, db, key)
	if err != nil {
		return nil, err
	}
	c := &counter{ctr: ctr, max: int64(math.MaxUint20), errFull: errChannelsUsedUp}
	if c.atFirstOpen, err = firstOpenValue(ctx, db, key, ctr.Value()); err != nil {
		return nil, err
	}
	return c, nil
}

// firstOpenValue returns the value that storage held at the first open of the counter
// at key. On the first open, it records value as that value.
func firstOpenValue(
	ctx context.Context,
	db kv.ReadWriter,
	key []byte,
	value int64,
) (int64, error) {
	record := append(slices.Clone(key), firstOpenSuffix...)
	b, closer, err := db.Get(record)
	if err == nil {
		first := int64(binary.LittleEndian.Uint64(b))
		return first, closer.Close()
	}
	if !errors.Is(err, query.ErrNotFound) {
		return 0, err
	}
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(value))
	return value, db.Set(ctx, record, buf[:])
}

// recordFirstOpen sets the value that issuedAtFirstOpen compares with to the value of
// the counter at the first call on the storage of db. key is the key of the counter.
func (c *counter) recordFirstOpen(
	ctx context.Context,
	db kv.ReadWriter,
	key []byte,
) (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.atFirstOpen, err = firstOpenValue(ctx, db, key, max(c.ctr.Value(), c.floor))
	return err
}

// issuedAtFirstOpen reports whether the counter was at or past value before its first
// add.
func (c *counter) issuedAtFirstOpen(value int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return value != 0 && value <= c.atFirstOpen
}

// issued reports whether the counter is at or past value, so no later add returns
// value.
func (c *counter) issued(value int64) bool {
	return value != 0 && value <= max(c.ctr.Value(), c.floor)
}

// add adds delta to the counter, counting up from floor while the counter holds less,
// and returns the new value. It returns errFull when the new value would pass max.
func (c *counter) add(ctx context.Context, delta int64) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	from := max(c.ctr.Value(), c.floor)
	if from+delta > c.max {
		return 0, c.errFull
	}
	return c.ctr.Add(ctx, from-c.ctr.Value()+delta)
}

// raise raises the counter to value when it holds less and floor is less, so no later
// add returns a value at or under value.
func (c *counter) raise(ctx context.Context, value int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if value <= max(c.ctr.Value(), c.floor) {
		return nil
	}
	_, err := c.ctr.Add(ctx, value-c.ctr.Value())
	return err
}

// skip raises the counter by n, or by half of what is left when that is less, so no
// later add returns a value in between. It never uses up the counter.
func (c *counter) skip(ctx context.Context, n int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	from := max(c.ctr.Value(), c.floor)
	_, err := c.ctr.Add(ctx, from-c.ctr.Value()+min(n, (c.max-from)/2))
	return err
}
