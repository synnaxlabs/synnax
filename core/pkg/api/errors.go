// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api

import (
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/recovery"
	"github.com/synnaxlabs/synnax/pkg/api/arc"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/synnax/pkg/api/impact"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// NewErrorCodec returns the codec for the errors that the Core and its clients send
// to each other.
func NewErrorCodec() *errors.Codec {
	return errors.NewCodec(
		freighter.ErrorProvider(),
		recovery.ErrorProvider(),
		query.ErrorProvider(),
		oidc.ErrorProvider(),
		unit.ErrorProvider(),
		linkErrorProvider(),
		cesium.ErrorProvider(),
		storage.ErrorProvider(),
		// A held time range can also be a validation error, and must encode as held.
		control.ErrorProvider(),
		validate.ErrorProvider(),
		arc.ErrorProvider(),
		impact.ErrorProvider(),
		auth.ErrorProvider(),
		license.ErrorProvider(),
		idempotency.ErrorProvider(),
	)
}
