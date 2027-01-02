// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware

import (
	"context"
	"fmt"
	"regexp"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
)

// numbered matches the number that a create adds to a taken name.
var numbered = regexp.MustCompile(` \(\d+\)$`)

// ScannedName returns the name that a scan gave a record, without the number that a
// create added to it: "T7-1234" for "T7-1234 (1)".
func ScannedName(name string) string { return numbered.ReplaceAllString(name, "") }

// HandleSource returns the source of the handle of a record that a scan finds on the
// rack with key: text, and the name of the rack when another record has that handle.
// The source of a rack that does not exist holds only text, since the store refuses
// the record and names the field.
func HandleSource(
	ctx context.Context,
	snap gorp.Snapshot,
	key rack.Key,
	text string,
) (group.HandleSource, error) {
	reader := gorp.WrapReader[rack.Key, *rack.Rack](snap)
	r, err := reader.Get(ctx, key)
	if errors.Is(err, query.ErrNotFound) {
		return group.HandleSource{Text: text}, nil
	}
	if err != nil {
		return group.HandleSource{}, err
	}
	return group.HandleSource{Text: text, IfTaken: r.Name}, nil
}

// AddressText returns the text of a for HandleOrder: its host, and its port if it has
// one.
func AddressText(a net.Address) string {
	if a.Port == nil {
		return a.Host
	}
	return fmt.Sprintf("%s:%05d", a.Host, *a.Port)
}

// HandleOrder returns the text that orders the records that an upgrade gives handles:
// by rack, then by place, such as an address.
func HandleOrder(key rack.Key, place string) string {
	return fmt.Sprintf("%010d %s", key, place)
}
