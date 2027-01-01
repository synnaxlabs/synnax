// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package hookkv provides an in-memory kv.DB whose transaction commits a test can
// intercept, and whose transaction reads and writes a test can fail.
package hookkv

import (
	"bytes"
	"context"
	"iter"
	"sync"
	"sync/atomic"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/samber/lo"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	pebblekvtestutil "github.com/synnaxlabs/x/kv/pebblekv/testutil"
	"github.com/synnaxlabs/x/set"
)

// Hook runs in place of a commit that it intercepts. commit applies the transaction.
type Hook func(commit func() error) error

// DB is a kv.DB whose transaction commits run through a Hook when one intercepts them.
// A commit runs through one hook at most: the hook of its context, or else a key hook
// that one of its keys matched. FailOp fails transaction operations. An operation
// outside a transaction is never intercepted or failed.
type DB struct {
	kv.DB
	mu     sync.Mutex
	keys   set.Set[*keyHook]
	faults set.Set[*fault]
}

// Op is a kind of transaction operation that FailOp can fail.
type Op uint8

const (
	// OpGet reads one key.
	OpGet Op = iota
	// OpIterate opens an iterator. Its key is the lower bound.
	OpIterate
	// OpSet sets one key.
	OpSet
	// OpDelete deletes one key.
	OpDelete
)

type fault struct {
	op     Op
	marker []byte
	err    error
}

type keyHook struct {
	marker []byte
	hook   Hook
}

// New opens a DB over an in-memory Pebble DB.
func New() *DB {
	d := &DB{keys: set.New[*keyHook](), faults: set.New[*fault]()}
	logger := pebblekvtestutil.NewNoopLogger()
	base := lo.Must(pebble.Open("", &pebble.Options{FS: vfs.NewMem(), Logger: logger}))
	d.DB = pebblekv.Wrap(base, pebblekv.Config{
		Logger:    logger,
		OnGet:     func(key []byte) error { return d.fail(OpGet, key) },
		OnIterate: func(lower []byte) error { return d.fail(OpIterate, lower) },
		OnSet:     func(key []byte) error { return d.fail(OpSet, key) },
		OnDelete:  func(key []byte) error { return d.fail(OpDelete, key) },
		OnCommit:  d.commit,
	})
	return d
}

type contextKey struct{}

// WithHook returns a context whose transaction commits run through hook.
func WithHook(ctx context.Context, hook Hook) context.Context {
	return context.WithValue(ctx, contextKey{}, hook)
}

// HookKey runs each commit that sets a key containing marker through hook, until
// remove is called.
func (d *DB) HookKey(marker []byte, hook Hook) (remove func()) {
	h := &keyHook{marker: marker, hook: hook}
	d.mu.Lock()
	d.keys.Add(h)
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		d.keys.Remove(h)
		d.mu.Unlock()
	}
}

// FailOp fails each transaction operation of kind op on a key that contains marker with
// err, until remove is called.
func (d *DB) FailOp(op Op, marker []byte, err error) (remove func()) {
	f := &fault{op: op, marker: marker, err: err}
	d.mu.Lock()
	d.faults.Add(f)
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		d.faults.Remove(f)
		d.mu.Unlock()
	}
}

func (d *DB) fail(op Op, key []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for f := range d.faults {
		if f.op == op && bytes.Contains(key, f.marker) {
			return f.err
		}
	}
	return nil
}

// Hold returns a Hook that holds the first commit it intercepts until release closes,
// and closes held once that commit waits. Later commits pass.
func Hold(held chan<- struct{}, release <-chan struct{}) Hook {
	var taken atomic.Bool
	return func(commit func() error) error {
		if taken.CompareAndSwap(false, true) {
			close(held)
			<-release
		}
		return commit()
	}
}

func (d *DB) match(key []byte) Hook {
	d.mu.Lock()
	defer d.mu.Unlock()
	for h := range d.keys {
		if bytes.Contains(key, h.marker) {
			return h.hook
		}
	}
	return nil
}

func (d *DB) commit(
	ctx context.Context,
	sets iter.Seq[[]byte],
	commit func() error,
) error {
	if hook, ok := ctx.Value(contextKey{}).(Hook); ok {
		return hook(commit)
	}
	for key := range sets {
		if hook := d.match(key); hook != nil {
			return hook(commit)
		}
	}
	return commit()
}
