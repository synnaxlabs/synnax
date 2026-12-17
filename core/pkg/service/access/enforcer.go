// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package access defines the actions, requests, and denial errors of access control in
// the Core. The rbac package decides each request.
package access

import (
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

type Request struct {
	Subject resource.ID
	Action  Action
	Objects []resource.ID
}
