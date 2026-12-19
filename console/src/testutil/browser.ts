// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "zod/compile";
import "@synnaxlabs/lyra/dist/base.css";
import "@synnaxlabs/pluto/dist/pluto.css";
import "@/app/App.css";

import { CSS } from "@synnaxlabs/lyra/css";
import { setupBrowser } from "@synnaxlabs/lyra/styletest";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { scheduler } from "@synnaxlabs/x";
import { failOnConsoleOutput } from "@synnaxlabs/x/testutil";
import { beforeAll, beforeEach, onTestFailed } from "vitest";
import { userEvent } from "vitest/browser";

import { traceResizeLoops } from "@/testutil/resizeLoop";

failOnConsoleOutput({
  // Monaco warns when a startup step is slow, which depends on the machine.
  ignore: [/Creation of workbench contribution '.+' took \d+ms/],
});
// Vitest prints the console output of passed tests, so only a failed test prints the
// loop reports.
const loopReports: string[] = [];
traceResizeLoops((report) => loopReports.push(report));
beforeEach(() => {
  loopReports.length = 0;
  onTestFailed(() => loopReports.forEach((report) => console.info(report)));
});
// setupBrowser parks the pointer again after a spec when the pointer left where it was
// parked. The warm-up below ends where it started, so its moves must not count: this
// listener, added before those of setupBrowser, hides them from setupBrowser.
let warmingUp = false;
for (const type of ["pointermove", "pointerdown", "pointerout"])
  window.addEventListener(
    type,
    (e) => {
      if (warmingUp) e.stopImmediatePropagation();
    },
    { capture: true },
  );
setupBrowser();
// The Console sets its theme on the document root, where drawings such as the Nebula
// backdrop read their colors.
CSS.applyVars(
  document.documentElement,
  Theming.toCSSVars(theme.themeZ.parse(theme.SYNNAX_LIGHT)),
);

// Testing Library unmounts each spec in an afterEach hook, which must run before the
// pointer reset of setupBrowser. Hooks run last-in first-out, so it loads after.
const { configure } = await import("@testing-library/react");
// The Lyra testutil imports Testing Library, so it also loads after setupBrowser.
const { createElementError, preloadMath, preloadTimeLanguage, stubClipboardWriteText } =
  await import("@synnaxlabs/lyra/testutil");
configure({
  // Waits allow 5 s, as in the jsdom setup.
  asyncUtilTimeout: 5000,
  // A browser has no DEBUG_PRINT_LIMIT, so a failed query prints the whole page.
  getElementError: createElementError(Number.POSITIVE_INFINITY),
});
preloadTimeLanguage();
preloadMath();
// A fired event carries no user activation, so the browser refuses each clipboard
// write. Monaco writes on each click in WebKit, so each spec gets a clipboard that
// takes them.
beforeEach(() => {
  stubClipboardWriteText();
});

// hoverCorner moves the real pointer to a 1 px corner of the page, where it hovers
// nothing.
const hoverCorner = async (
  corner: "top: 0; left: 0" | "bottom: 0; right: 0",
): Promise<void> => {
  const el = document.createElement("div");
  el.style.cssText = `position: fixed; ${corner}; width: 1px; height: 1px`;
  document.body.appendChild(el);
  try {
    await userEvent.hover(el, { force: true });
  } finally {
    el.remove();
  }
};

// WebKit can draw no frame for seconds after the first real pointer move of a page, and
// a Playwright pointer command waits for frames, so the first one can use up a spec
// timeout. These moves pay that cost before the specs of each file, under the hook
// timeout. A hover to where the pointer already is sends no move, so the pointer goes
// to the far corner first, then back to the corner where setupBrowser parks it.
beforeAll(async () => {
  warmingUp = true;
  try {
    await hoverCorner("top: 0; left: 0");
    await hoverCorner("bottom: 0; right: 0");
    // WebKit sends the events of a move in its next frame.
    await scheduler.nextFrame();
  } finally {
    warmingUp = false;
  }
});
