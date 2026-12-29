// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tcp } from "@/tcp";
import { describeCompareCursors } from "@/testutil";

const record = (key: string, name: string): tcp.server.Server =>
  tcp.server.serverZ.parse({
    key,
    rack: 1,
    name,
    address: { host: "10.0.0.2", port: 502 },
  });

describeCompareCursors(tcp.server, record);
