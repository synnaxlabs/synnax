// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"io"

	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/api/core"
	"github.com/synnaxlabs/x/errors"
)

// backupEncoder writes a core.BackupResponse as a tar archive.
type backupEncoder struct{}

var _ http.Encoder = backupEncoder{}

// ContentType implements http.Encoder.
func (backupEncoder) ContentType() string { return "application/x-tar" }

// EncodeStream implements http.Encoder. It makes the backup, so a backup that fails
// before its first byte is still an ordinary error response.
func (backupEncoder) EncodeStream(ctx context.Context, w io.Writer, value any) error {
	res, ok := value.(core.BackupResponse)
	if !ok {
		return errors.Newf("[api.Backup] cannot encode a value of type %T", value)
	}
	return res.Write(ctx, w)
}
