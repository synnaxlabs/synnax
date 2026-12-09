// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package hookkv provides a kv.DB whose transaction commits a test can intercept, and
// whose transaction reads and writes a test can fail.
package hookkv

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/x/kv"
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

// Wrap returns a DB over db.
func Wrap(db kv.DB) *DB {
	return &DB{DB: db, keys: set.New[*keyHook](), faults: set.New[*fault]()}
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

// OpenTx implements kv.DB.
func (d *DB) OpenTx() kv.Tx { return &tx{Tx: d.DB.OpenTx(), db: d} }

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

type tx struct {
	kv.Tx
	db      *DB
	keyHook Hook
}

// Get implements kv.Reader.
func (t *tx) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if err := t.db.fail(OpGet, key); err != nil {
		return nil, nil, err
	}
	return t.Tx.Get(key, opts...)
}

// OpenIterator implements kv.Reader.
func (t *tx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if err := t.db.fail(OpIterate, opts.LowerBound); err != nil {
		return nil, err
	}
	return t.Tx.OpenIterator(opts)
}

// Delete implements kv.Writer.
func (t *tx) Delete(ctx context.Context, key []byte) error {
	if err := t.db.fail(OpDelete, key); err != nil {
		return err
	}
	return t.Tx.Delete(ctx, key)
}

// Set implements kv.Writer.
func (t *tx) Set(ctx context.Context, key, value []byte) error {
	if err := t.db.fail(OpSet, key); err != nil {
		return err
	}
	if t.keyHook == nil {
		t.keyHook = t.db.match(key)
	}
	return t.Tx.Set(ctx, key, value)
}

// Commit implements kv.Tx.
func (t *tx) Commit(ctx context.Context, opts ...any) error {
	commit := func() error { return t.Tx.Commit(ctx, opts...) }
	if hook, ok := ctx.Value(contextKey{}).(Hook); ok {
		return hook(commit)
	}
	if t.keyHook != nil {
		return t.keyHook(commit)
	}
	return commit()
}
