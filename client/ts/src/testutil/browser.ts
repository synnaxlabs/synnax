// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "zod/compile";

import { failOnConsoleOutput, reportBigInts } from "@synnaxlabs/x/testutil";
import { beforeAll } from "vitest";
import { commands, server } from "vitest/browser";

declare module "vitest/browser" {
  interface BrowserCommands {
    collectGarbage: () => Promise<void>;
  }
}

failOnConsoleOutput();
reportBigInts();

// Firefox can free the pages of past spec files in one pause of many seconds.
if (server.browser === "firefox")
  beforeAll(async () => await commands.collectGarbage());
