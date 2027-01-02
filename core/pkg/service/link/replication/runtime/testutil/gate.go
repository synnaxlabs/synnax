// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"net/http"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
)

// gate serves a handler, and can hold its answers on one path, and refuse the calls on
// another.
type gate struct {
	http.Handler
	held    atomic.Pointer[held]
	refused atomic.Pointer[string]
}

type held struct {
	path string
	// ask closes asked, and is safe to call again.
	ask   func()
	asked chan struct{}
	open  chan struct{}
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := g.held.Load(); h != nil && r.URL.Path == h.path {
		h.ask()
		<-h.open
	}
	if p := g.refused.Load(); p != nil && r.URL.Path == *p {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	g.Handler.ServeHTTP(w, r)
}

// RefuseCalls makes a Core of Serve answer each new call on path with the status 503,
// until accept or until the end of the spec. Its links stay up meanwhile.
func (c *Core) RefuseCalls(path string) (accept func()) {
	GinkgoHelper()
	c.gate.refused.Store(&path)
	accept = func() { c.gate.refused.Store(nil) }
	DeferCleanup(accept)
	return accept
}

// HoldAnswers makes a Core of Serve answer no new call on path until release, or until
// the end of the spec. Its links stay up meanwhile. The Core closes asked when the
// first call arrives.
func (c *Core) HoldAnswers(path string) (asked <-chan struct{}, release func()) {
	GinkgoHelper()
	h := &held{path: path, asked: make(chan struct{}), open: make(chan struct{})}
	h.ask = sync.OnceFunc(func() { close(h.asked) })
	c.gate.held.Store(h)
	release = sync.OnceFunc(func() {
		c.gate.held.Store(nil)
		close(h.open)
	})
	DeferCleanup(release)
	return h.asked, release
}
