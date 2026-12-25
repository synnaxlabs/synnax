// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Code, Panel as PlutoPanel } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent } from "@testing-library/react";
import { Suspense } from "react";
import { describe, expect, it } from "vitest";

import { Editor } from "@/feature/arc/editor";
import { CSS } from "@/platform/css";
import { createResourceTab } from "@/platform/panel/testutil";
import { createConsoleWrapper, renderSuspended } from "@/testutil";

const client = createTestClient();

const { Content } = Editor.TABS[arc.TYPE_RESOURCE_ID.type];

await Content.preload();

// Monaco loads its whole runtime on the first editor of the page.
const MONACO_TIMEOUT = 60_000;

const find = (container: HTMLElement, selector: string): HTMLElement => {
  const el = container.querySelector<HTMLElement>(selector);
  if (el == null) throw new Error(`found no ${selector}`);
  return el;
};

const SCROLLBAR = ".monaco-editor .editor-scrollable > .scrollbar.horizontal";

const renderEditor = async (width: number): Promise<HTMLElement> => {
  const { key } = await client.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source: { mode: "text", text: { raw: `// ${"long line ".repeat(60)}` } },
  });
  const { wrapper } = await createConsoleWrapper({ client });
  const { panelKey, tabKey } = await createResourceTab(client, arc.resourceID(key));
  const { container } = await renderSuspended(
    <Code.Provider>
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          <div
            className={CSS.B("arc")}
            style={{ width, height: 600, display: "flex", flexDirection: "column" }}
          >
            <Suspense fallback={null}>
              <Content />
            </Suspense>
          </div>
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>
    </Code.Provider>,
    { wrapper },
  );
  await expect
    .poll(() => container.querySelector(SCROLLBAR), { timeout: MONACO_TIMEOUT })
    .not.toBeNull();
  return container;
};

describe("Arc editor layout", { timeout: MONACO_TIMEOUT }, () => {
  it.each([500, 900])(
    "should keep the horizontal scrollbar above the task controls at %i px",
    async (width) => {
      const container = await renderEditor(width);
      const controls = find(container, ".console-arc-editor__controls");
      const gap = (): number =>
        controls.getBoundingClientRect().top -
        find(container, SCROLLBAR).getBoundingClientRect().bottom;
      await expect.poll(gap).toBeGreaterThanOrEqual(0);
      const { height } = controls.getBoundingClientRect();
      fireEvent.click(find(controls, ".console-task-status"));
      // A long status makes the controls taller, as an error with a trace does.
      find(controls, ".console-task-status").style.minHeight = "200px";
      await expect
        .poll(() => controls.getBoundingClientRect().height)
        .toBeGreaterThan(height);
      await expect.poll(gap).toBeGreaterThanOrEqual(0);
      const { bottom } = controls.getBoundingClientRect();
      const box = find(container, ".console-arc").getBoundingClientRect();
      expect(bottom).toBeLessThan(box.bottom);
    },
  );
});
