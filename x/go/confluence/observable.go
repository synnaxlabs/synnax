// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package confluence

import (
	"context"

	"github.com/synnaxlabs/x/observe"
)

// ObservableSubscriber is a Sink that allows callers to subscribe to values passed to
// it.
type ObservableSubscriber[V Value] struct {
	UnarySink[V]
	observe.Observer[V]
}

func (o *ObservableSubscriber[V]) sink(ctx context.Context, v V) error {
	o.Notify(ctx, v)
	return nil
}

// NewObservableSubscriber creates a new ObservableSubscriber Segment.
func NewObservableSubscriber[V Value]() *ObservableSubscriber[V] {
	o := &ObservableSubscriber[V]{Observer: observe.New[V]()}
	o.Sink = o.sink
	return o
}
