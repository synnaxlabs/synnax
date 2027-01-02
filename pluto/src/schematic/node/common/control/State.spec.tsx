// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { TestProvider } from "@/schematic/control/testutil";
import { Control } from "@/schematic/node/common/control";
import { Grid } from "@/schematic/node/common/grid";
import { click, createControl, type TestControl } from "@/telem/control/parts/testutil";
import { render } from "@/testutil";

interface RenderOptions {
  config?: Control.StateConfig;
  deleted?: boolean;
  editable?: boolean;
}

interface NodeProps extends Required<RenderOptions> {
  channels: channel.Key[];
}

const Node = ({ channels, config, deleted, editable }: NodeProps): ReactElement => {
  Control.usePart("node", "XV-1", channels);
  return (
    <div data-id="node">
      <Grid.Grid nodeKey="node" editable={editable} onPlacesChange={() => {}}>
        <Control.State
          nodeKey="node"
          config={config}
          channels={channels}
          deleted={deleted}
        />
      </Grid.Grid>
    </div>
  );
};

describe("Control.State", () => {
  let control: TestControl;
  beforeEach(() => {
    control = createControl();
  });

  const renderState = async (
    channels: channel.Key[],
    {
      config = Control.stateConfigZ.parse({}),
      deleted = false,
      editable = false,
    }: RenderOptions = {},
  ): Promise<HTMLElement | null> => {
    const { container } = render(
      <ReactFlowProvider>
        <Haul.Provider>
          <TestProvider editable={editable}>
            <Node
              channels={channels}
              config={config}
              deleted={deleted}
              editable={editable}
            />
          </TestProvider>
        </Haul.Provider>
      </ReactFlowProvider>,
      { registry: control.registry, synnax: { props: null } },
    );
    await control.hold({ channel: 7, key: "purge" });
    return container.querySelector<HTMLElement>(".pluto-symbol-control-icon");
  };

  it("should show nothing for the zero channel", async () => {
    expect(await renderState([0])).toBeNull();
  });

  it("should show who has control of a channel", async () => {
    const icon = await renderState([7]);
    expect(icon?.getAttribute("aria-label")).toContain("purge has control.");
  });

  it("should take control of every channel but the zero channel", async () => {
    await click(await renderState([7, 0, 8]));
    expect(control.takes).toEqual([{ channels: [7, 8], absolute: false }]);
  });

  it("should hide with a deleted channel", async () => {
    expect(await renderState([7], { deleted: true })).toBeNull();
  });

  it("should hide when a person hid it", async () => {
    const config = Control.stateConfigZ.parse({ hidden: true });
    expect(await renderState([7], { config })).toBeNull();
  });

  it("should keep its own class and take the drag classes of the grid", async () => {
    const icon = await renderState([7], { editable: true });
    expect(icon?.classList).toContain("pluto-grid__movable");
    expect(icon?.classList).toContain("nodrag");
  });

  it("should not send a take while a person can drag it", async () => {
    const icon = await renderState([7], { editable: true });
    expect(icon?.getAttribute("aria-label")).toBe("Control icon");
    await click(icon);
    expect(control.takes).toEqual([]);
  });
});
