// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package upgrade

import (
	"github.com/synnaxlabs/x/errors"
)

// ErrDeletesDamaged marks an error of the error handler: Open found damaged records
// of deletes, and the channels that they deleted keep their data.
var ErrDeletesDamaged = errors.New("damaged channel deletes")
