// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "zod/compile";
import "@/theming/base.css";

import { failOnConsoleOutput, reportBigInts } from "@synnaxlabs/x/testutil";

import { setupBrowser } from "@/styletest";

failOnConsoleOutput();
reportBigInts();
setupBrowser();

declare module "vitest/browser" {
  interface BrowserCommands {
    /** Turns the operating system's Reduce motion setting on or off for the page. */
    emulateReducedMotion: (reduced: boolean) => Promise<void>;
  }
}
