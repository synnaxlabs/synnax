// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
)

// TaskRackMigration removes details.rack from each task status where it is 0. A rack of
// 0 meant no rack, which a task status now gives by leaving the rack out.
var TaskRackMigration = migrate.New(
	"v63_task_status_optional_rack",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		var statuses []stored
		if err := gorp.BindValues(gorp.NewRetrieve[Key, *stored]().
			Where(gorp.Match[Key](func(_ gorp.Context, s *stored) (bool, error) {
				return s.Owner != nil && s.Owner.Type == resource.TypeTask, nil
			})), &statuses).
			Exec(ctx, tx); err != nil {
			return err
		}
		changed := make([]*stored, 0, len(statuses))
		for i := range statuses {
			s := &statuses[i]
			details, dropped, err := dropZeroRack(s.Details)
			if err != nil {
				return errors.Wrapf(err, "details of status %s", s.Key)
			}
			if dropped {
				s.Details = details
				changed = append(changed, s)
			}
		}
		return gorp.WrapWriter[Key, *stored](tx).Set(ctx, changed...)
	},
)

// dropZeroRack removes the rack field from details when it is the number 0.
func dropZeroRack(details json.RawMessage) (json.RawMessage, bool, error) {
	if !bytes.HasPrefix(bytes.TrimSpace(details), []byte("{")) {
		return details, false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(details, &fields); err != nil {
		return nil, false, err
	}
	rack, ok := fields["rack"]
	if !ok {
		return details, false, nil
	}
	if !isZeroRack(rack) {
		return details, false, nil
	}
	delete(fields, "rack")
	next, err := json.Marshal(fields)
	return next, err == nil, err
}

// isZeroRack returns true when rack is the JSON number 0. A rack that is not a number
// is
// not 0.
func isZeroRack(rack json.RawMessage) bool {
	var key json.Number
	return json.Unmarshal(rack, &key) == nil && key == "0"
}
