// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate

import (
	"context"
	"sync"

	"github.com/synnaxlabs/gorp"
)

// readFailure is why Reveal could not read a file of a certificate.
type readFailure struct{ file, cause string }

// readFailures holds the failure that the Service last logged for each certificate that
// it cannot read. The scan tasks read each certificate every few seconds, and one entry
// in the log for each failure is enough. It is safe for concurrent use.
type readFailures struct {
	mu   sync.Mutex
	last map[Key]readFailure
}

// add records f for the certificate with key, and reports whether f differs from the
// failure recorded before.
func (r *readFailures) add(key Key, f readFailure) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.last[key]; ok && last == f {
		return false
	}
	r.last[key] = f
	return true
}

// remove forgets the failure of the certificate with key.
func (r *readFailures) remove(key Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.last, key)
}

// followCommit forgets the failure of each certificate that c deletes.
func (s *Service) followCommit(_ context.Context, c gorp.Commit) {
	for ch := range s.table.Changes(c) {
		if ch.Kind == gorp.ChangeDelete {
			s.failures.remove(ch.Key)
		}
	}
}
