// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/group"
)

// setName gives the group key the name name through w.
func setName(ctx context.Context, w group.Writer, key group.Key, name string) error {
	return w.Apply(ctx, key, group.NewSetAction(group.SetPayload{
		Path: []string{"name"}, Value: name,
	}))
}
