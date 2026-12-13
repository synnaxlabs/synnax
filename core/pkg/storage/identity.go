// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"context"
	"encoding/binary"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
)

// identityKey is the key of the Cesium database identity in the key-value store, 8
// bytes little endian. It is a raw key, not a Gorp record, since it names the Cesium
// files of this Core. Every undo restores the store, so it rolls the key back with it.
var identityKey = []byte("cesium.identity")

// readIdentity returns the Cesium database identity that db holds, or 0 when it holds
// none.
func readIdentity(db kv.DB) (uint64, error) {
	b, closer, err := db.Get(identityKey)
	if errors.Is(err, query.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var id uint64
	if len(b) == 8 {
		id = binary.LittleEndian.Uint64(b)
	} else {
		err = errors.Newf("the Cesium identity has %d bytes, not 8", len(b))
	}
	return id, errors.Combine(err, closer.Close())
}

// writeIdentity stores id as the Cesium database identity in db.
func writeIdentity(ctx context.Context, db kv.DB, id uint64) error {
	return db.Set(ctx, identityKey, binary.LittleEndian.AppendUint64(nil, id))
}
