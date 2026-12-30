// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

/** The type of the task that lists the serial ports of the host of a Driver. */
export const SCAN_TYPE = "serial_scan";

/** The command that makes the scan task list the serial ports of its host. */
export const LIST_PORTS_COMMAND_TYPE = "list_ports";

/** A serial port that a Driver finds on its host. */
export const listedPortZ = z.object({
  /** path is the path that opens the port, such as COM3 or /dev/ttyUSB0. */
  path: z.string(),
  /**
   * description is what the host says the port is, such as its USB product string. It
   * is absent when the host gives none.
   */
  description: z.string().optional(),
});

export interface ListedPort extends z.infer<typeof listedPortZ> {}

/** The data of the reply to a list ports command. */
export const listPortsReplyZ = z.object({ ports: z.array(listedPortZ) });
