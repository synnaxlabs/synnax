// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package freighter

import "context"

type onAuthenticatedKey struct{}

// WithOnAuthenticated returns a child of ctx on which Authenticated calls fn. A
// transport uses it to learn that a request has a caller with a valid session. fn must
// be safe to call more than once and from several goroutines.
func WithOnAuthenticated(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, onAuthenticatedKey{}, fn)
}

// Authenticated tells the transport of a request that its caller has a valid session.
// ctx is the context of the request. It does nothing when the transport does not ask.
func Authenticated(ctx context.Context) {
	if fn, ok := ctx.Value(onAuthenticatedKey{}).(func()); ok {
		fn()
	}
}
