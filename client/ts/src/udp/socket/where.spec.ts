// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describeCompareCursors } from "@/testutil";
import { udp } from "@/udp";

const record = (key: string, name: string): udp.socket.Socket =>
  udp.socket.socketZ.parse({ key, rack: 1, name, local: { port: 5032 } });

describeCompareCursors(udp.socket, record);
