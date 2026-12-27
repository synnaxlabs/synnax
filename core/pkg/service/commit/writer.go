// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package commit

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
)

// Writer stores commits in one transaction.
type Writer struct {
	tx    gorp.Tx
	table *gorp.Table[Key, *Commit]
	clock xtime.Clock
}

// Set stores c as the commit of its unit, in place of the commit that the unit had. The
// unit is c.Project, or the Core-wide part when c.Project is nil. Set gives c its key
// and the current time. It returns an error wrapping validate.ErrValidation when c.Hash
// is not a full commit hash, or when the project or the user of c does not exist.
func (w Writer) Set(ctx context.Context, c *Commit) error {
	c.Key = keyOf(c.Project)
	c.Time = telem.NewTimeStamp(w.clock.Now())
	if err := c.Validate(); err != nil {
		return err
	}
	return w.table.NewCreate().Entry(c).Exec(ctx, w.tx)
}
