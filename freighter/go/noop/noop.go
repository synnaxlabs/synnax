// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package noop gives unary and stream servers that accept handlers and do nothing with
// them. Use them where a transport must exist but must not serve requests.
package noop

import (
	"context"

	"github.com/synnaxlabs/freighter"
)

type UnaryServer[RQ, RS freighter.Payload] struct{ freighter.Reporter }

var _ freighter.UnaryServer[any, any] = (*UnaryServer[any, any])(nil)

func (UnaryServer[RQ, RS]) Use(...freighter.Middleware) {}

func (UnaryServer[RQ, RS]) BindHandler(freighter.UnaryHandler[RQ, RS]) {}

type StreamServer[RQ, RS freighter.Payload] struct{ freighter.Reporter }

var _ freighter.StreamServer[any, any] = (*StreamServer[any, any])(nil)

func (StreamServer[RQ, RS]) Use(...freighter.Middleware) {}

func (StreamServer[RQ, RS]) BindHandler(
	func(context.Context, freighter.ServerStream[RQ, RS]) error,
) {
}
