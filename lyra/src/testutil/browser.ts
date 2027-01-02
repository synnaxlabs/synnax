// Copyright 2027 Synnax Labs, Inc.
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

// Testing Library unmounts each spec in an afterEach hook, which must run before the
// pointer reset of setupBrowser. Hooks run last-in first-out, so it loads after.
const { configure } = await import("@testing-library/react");
// Waits allow 5 s, as in the jsdom setup.
configure({ asyncUtilTimeout: 5000 });
