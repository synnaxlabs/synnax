// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package auth holds the protobuf types of the authentication routes that the Core
// serves over gRPC. It also translates resource IDs to and from their protobuf form.
package auth

import "github.com/synnaxlabs/synnax/pkg/service/resource"

// SubjectForward translates a resource ID to its protobuf subject.
func SubjectForward(id resource.ID) *Subject {
	return &Subject{Type: string(id.Type), Key: id.Key}
}

// SubjectBackward translates a protobuf subject to a resource ID. A nil subject is the
// zero ID.
func SubjectBackward(s *Subject) resource.ID {
	if s == nil {
		return resource.ID{}
	}
	return resource.ID{Type: resource.Type(s.Type), Key: s.Key}
}
