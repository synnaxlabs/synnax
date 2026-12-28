// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package access

import (
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Subject is who a request acts for: a user or a rack, or a session that a scope
// narrows to a part of what one of them may do.
type Subject struct {
	id    resource.ID
	scope *auth.Scope
}

// SubjectOf returns the subject of the requests that session sends.
func SubjectOf(session auth.Session) Subject {
	return Subject{id: session.Subject, scope: session.Scope}
}

// ID returns the user or rack that logged in. It says nothing of what the subject may
// do: use Is to ask whether the subject is that user or rack.
func (s Subject) ID() resource.ID { return s.id }

// Scope returns what narrows the subject, or nil when nothing does.
func (s Subject) Scope() *auth.Scope { return s.scope }

// Is reports whether the subject is the user or rack with id, and so acts on what
// belongs to it, such as its password, with no grant. A narrowed subject is nobody.
func (s Subject) Is(id resource.ID) bool { return s.scope == nil && s.id == id }

// String returns the ID of the user or rack, after the name of the scope of a narrowed
// subject.
func (s Subject) String() string {
	if s.scope == nil {
		return s.id.String()
	}
	return s.scope.Name + " (" + s.id.String() + ")"
}
