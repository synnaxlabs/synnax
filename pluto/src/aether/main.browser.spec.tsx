// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { disableActEnvironment } from "@synnaxlabs/lyra/testutil";
import { waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { describe, expect, it } from "vitest";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";

// Testing Library renders inside act, which runs the commit in a microtask. These specs
// commit from a task, as a click does.
disableActEnvironment();

const REGISTRY: aether.ComponentRegistry = {
  [aetherTest.Composite.TYPE]: aetherTest.Composite,
  [aetherTest.Leaf.TYPE]: aetherTest.Leaf,
};

const MARKUP = '<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0H1"/></svg>';

const parse = (el: SVGSVGElement | null): void => {
  if (el != null) new DOMParser().parseFromString(MARKUP, "image/svg+xml");
};

// Parses markup in its ref callback, as a schematic symbol does when it draws.
const Drawing = (): ReactElement => <svg ref={parse} />;

const Leaf = (): null => {
  Aether.use({
    type: aetherTest.Leaf.TYPE,
    schema: aetherTest.leafStateZ,
    initialState: {},
  });
  return null;
};

const Parent = ({ children }: PropsWithChildren): ReactElement => {
  const [{ path }] = Aether.use({
    type: aetherTest.Composite.TYPE,
    schema: aetherTest.compositeStateZ,
    initialState: {},
  });
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

describe("Aether", () => {
  it("should create a child when markup parses between its attach and its parent's", async () => {
    // In a commit that runs from a task, WebKit drains microtasks inside DOMParser. The
    // drawing's ref runs after the leaf attaches and before the parent does, so a flush
    // goes out in the middle of the commit.
    const [workerSide, mainSide] = aether.createMockPair();
    const root = aether.render({ worker: workerSide, registry: REGISTRY });
    const container = document.body.appendChild(document.createElement("div"));
    const reactRoot = createRoot(container);
    await new Promise<void>((resolve) =>
      setTimeout(() => {
        flushSync(() =>
          reactRoot.render(
            <Aether.Provider worker={mainSide}>
              <Parent>
                <Leaf />
                <Drawing />
              </Parent>
            </Aether.Provider>,
          ),
        );
        resolve();
      }),
    );
    await waitFor(() => expect(root.children).toHaveLength(1));
    const parent = root.children[0] as aetherTest.Composite;
    expect(parent.children).toHaveLength(1);
    reactRoot.unmount();
    container.remove();
  });
});
