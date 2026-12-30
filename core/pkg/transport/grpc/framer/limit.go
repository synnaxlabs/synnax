// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"github.com/synnaxlabs/freighter/grpc"
	"google.golang.org/protobuf/encoding/protowire"
)

var _ grpc.BulkMessage = (*WriterRequest)(nil)

// BulkField implements grpc.BulkMessage. The buffer holds an encoded frame, whose
// samples can take more bytes than any other request.
func (*WriterRequest) BulkField() protowire.Number { return 4 }
