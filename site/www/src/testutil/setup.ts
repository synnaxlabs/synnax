// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ResizeObserver } from "@juggle/resize-observer";
import { failOnConsoleOutput } from "@synnaxlabs/x/testutil";
import { cleanup } from "@testing-library/react";
import { afterEach } from "vitest";

// jsdom has no ResizeObserver, and Lyra's text input observes its own size. It has no
// matchMedia either, so no media query matches.
const matchMedia = () => ({
  matches: false,
  addEventListener: () => {},
  removeEventListener: () => {},
});
Object.assign(globalThis, { ResizeObserver, matchMedia });
failOnConsoleOutput();
afterEach(cleanup);
