// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package fault raises a Core status for each storage error that the Core survives.
package fault

import (
	"context"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// Config is the configuration of a Reporter.
type Config struct {
	// Instrumentation logs each error.
	alamos.Instrumentation
}

// Reporter raises a Core status for each storage error that the Core survives. It logs
// each error, and it raises the statuses once Bind gives it the status service. A
// Reporter is safe for concurrent use.
type Reporter struct {
	ins  alamos.Instrumentation
	wake chan struct{}
	mu   struct {
		sync.Mutex
		// pending holds the errors that Run has not raised, in order.
		pending  []error
		db       *gorp.DB
		statuses *status.Service
	}
}

// New returns a Reporter of cfg.
func New(cfg Config) *Reporter {
	return &Reporter{ins: cfg.Instrumentation, wake: make(chan struct{}, 1)}
}

// Handle logs err and queues its status for Run. It never blocks, so it can be the
// error handler of the storage layer.
func (r *Reporter) Handle(err error) {
	r.ins.L.Error("survived a storage fault", zap.Error(err))
	r.mu.Lock()
	r.mu.pending = append(r.mu.pending, err)
	r.mu.Unlock()
	r.signal()
}

// Bind gives r the status service that it raises statuses through in db. Call it once,
// when the service layer opens.
func (r *Reporter) Bind(db *gorp.DB, statuses *status.Service) {
	r.mu.Lock()
	r.mu.db, r.mu.statuses = db, statuses
	r.mu.Unlock()
	r.signal()
}

func (r *Reporter) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run raises the status of each queued error once r is bound, until ctx ends. It
// returns nil when ctx ends.
func (r *Reporter) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.wake:
		}
		r.mu.Lock()
		db, statuses := r.mu.db, r.mu.statuses
		var pending []error
		if statuses != nil {
			pending, r.mu.pending = r.mu.pending, nil
		}
		r.mu.Unlock()
		for _, err := range pending {
			st := status.Status[any]{
				Variant:     status.VariantError,
				Message:     "Failed to delete the data of deleted channels",
				Description: err.Error(),
				Time:        telem.Now(),
			}
			if err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return statuses.NewWriter(tx).Set(ctx, &st)
			}); err != nil {
				r.ins.L.Error(
					"failed to raise the status of a storage fault",
					zap.Error(err),
				)
			}
		}
	}
}
