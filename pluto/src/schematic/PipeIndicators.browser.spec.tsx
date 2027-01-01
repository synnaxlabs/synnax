// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { type channel, connection, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { box, id, TimeSpan, uuid, xy } from "@synnaxlabs/x";
import { type ReactElement, useEffect } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Errors } from "@/errors";
import { Schematic } from "@/schematic";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { diagram } from "@/vis/diagram/aether";
import { Problem } from "@/vis/problem";
import { canvasTest } from "@/vis/render/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { symbolNode } from "@/vis/symbolNode/aether";

type NewNode = NonNullable<schematic.New["nodes"]>[number];
type NewEdge = NonNullable<schematic.New["edges"]>[number];

interface Parts {
  nodes: NewNode[];
  edges: NewEdge[];
}

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

const INDICATOR = ".pluto-pipe-indicator";

/** The channels that the lines and symbols read. None sends anything at first. */
let flows: channel.Key[] = [];

beforeAll(async () => {
  const channels = await client.channels.create(
    Array.from({ length: 4 }, () => ({
      name: `flow_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
    })),
  );
  flows = channels.map(({ key }) => key);
});

const symbol = (
  key: string,
  name: string,
  x: number,
  y: number,
  config: Partial<schematic.SymbolNodeConfig> = {},
): NewNode => ({
  key,
  name: key,
  position: { x, y },
  config: { variant: "symbol", spec: { type: "builtin", name }, ...config },
});

const line = (
  key: string,
  [sourceNode, sourceParam]: [string, string],
  [targetNode, targetParam]: [string, string],
  flow: channel.Key,
  config: Partial<schematic.PipeEdgeConfig> = {},
): NewEdge => ({
  key,
  source: { node: sourceNode, param: sourceParam },
  target: { node: targetNode, param: targetParam },
  config: {
    variant: "pipe",
    states: [
      schematic.stateBindingZ.parse({
        key: "flow",
        source: { type: "channel", key: flow },
      }),
    ],
    ...config,
  },
});

/** A valve on the left and one far on the right, with a symbol between them. */
const inline = (name: string): Parts => ({
  nodes: [
    symbol("left", "valve", 0, 0),
    symbol("middle", name, 160, 0),
    symbol("right", "valve", 520, 0),
  ],
  edges: [
    line("short", ["left", "2"], ["middle", "1"], flows[0]),
    line("long", ["middle", "2"], ["right", "1"], flows[1]),
  ],
});

/** A header with a tee, whose branch goes down to a third valve. */
const branched = (): Parts => {
  const { nodes, edges } = inline("t_junction");
  return {
    nodes: [...nodes, symbol("down", "valve", 130, 180, { orientation: "top" })],
    edges: [...edges, line("branch", ["middle", "3"], ["down", "1"], flows[2])],
  };
};

interface FocusProps {
  /** The keys of the parts to keep. Null fades nothing. */
  parts: ReadonlySet<string> | null;
}

const Focus = ({ parts }: FocusProps): null => {
  Problem.useFocus(parts);
  return null;
};

interface CausesProps {
  onChange: (count: number) => void;
}

const Causes = ({ onChange }: CausesProps): null => {
  const { length } = Problem.useCauses();
  useEffect(() => onChange(length), [length]);
  return null;
};

interface ViewOptions {
  editable?: boolean;
  focus?: ReadonlySet<string> | null;
}

const draw = async (
  parts: Parts,
  { editable = false, focus = null }: ViewOptions = {},
) => {
  const project = await client.projects.create({ name: `project_${uuid.create()}` });
  const { key } = await client.schematics.create({
    ...parts,
    project: project.key,
    name: "schematic",
  });
  const { sources, factory } = TelemTest.createChannels();
  const onCauses = vi.fn<CausesProps["onChange"]>();
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    connectionStatus: CONNECTED,
    controlled: true,
    additionalRegistry: {
      ...button.REGISTRY,
      ...diagram.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...symbolNode.REGISTRY,
    },
    renderContext: canvasTest.record(),
    telemFactories: [factory],
  });
  const view = (focus: ReadonlySet<string> | null): ReactElement => (
    <Wrapper>
      <Tooltip.Config delay={TimeSpan.ZERO}>
        <div style={{ width: 1000, height: 600 }}>
          <Errors.SuspenseBoundary loading={null}>
            <Schematic.Suspended schematicKey={key}>
              <Schematic.Schematic
                editable={editable}
                visible
                onEditableChange={() => {}}
                viewportMode="zoom"
                onViewportModeChange={() => {}}
                selected={[]}
                onSelectionChange={() => {}}
                snap={{ disabled: true, mode: "partner" }}
                onSnapChange={() => {}}
              >
                <Focus parts={focus} />
                <Causes onChange={onCauses} />
              </Schematic.Schematic>
            </Schematic.Suspended>
          </Errors.SuspenseBoundary>
        </div>
      </Tooltip.Config>
    </Wrapper>
  );
  const { container, rerender } = await renderThemed(view(focus));
  return {
    container,
    setFocus: async (next: ReadonlySet<string> | null) => await rerender(view(next)),
    send: (channel: channel.Key, value: number) =>
      sources.get(channel)?.setValue(value),
    // Waits for the Core to say why the data is lost, which can be after the indicators
    // show.
    causes: async (): Promise<void> =>
      await expect.poll(() => onCauses.mock.lastCall?.[0]).toBeGreaterThan(0),
    // The indicators once there are so many of them.
    find: async (count: number): Promise<Element[]> =>
      await vi.waitFor(
        () => {
          const found = [...container.querySelectorAll(INDICATOR)];
          expect(found).toHaveLength(count);
          return found;
        },
        { timeout: 6000 },
      ),
    portOf: (node: string, port: string): xy.XY => {
      const handle = container.querySelector(
        `.react-flow__node[data-id="${node}"] [data-handleid="${port}"]`,
      );
      if (handle == null) throw new Error(`no port ${port} on ${node}`);
      return box.center(box.construct(handle));
    },
  };
};

const centerOf = (el: Element): xy.XY => box.center(box.construct(el));

describe("PipeIndicators", () => {
  it("should show one indicator for a pipe that branches at a tee", async () => {
    const { find } = await draw(branched());
    const [indicator] = await find(1);
    expect(indicator.querySelectorAll('[aria-label="Unknown"]')).toHaveLength(1);
  });

  it("should show one indicator for a pipe on both sides of a check valve", async () => {
    const { find } = await draw(inline("check_valve"));
    await find(1);
  });

  it("should show one indicator for the pipe on each side of a valve", async () => {
    const { find } = await draw(inline("valve"));
    await find(2);
  });

  it("should sit in the middle of the longest straight stretch", async () => {
    const { find, portOf } = await draw(branched());
    const [indicator] = await find(1);
    const { x, y } = centerOf(indicator);
    const from = portOf("middle", "2");
    const to = portOf("right", "1");
    expect(Math.abs(y - to.y)).toBeLessThan(1);
    expect(Math.abs(x - (from.x + to.x) / 2)).toBeLessThan((to.x - from.x) / 20);
  });

  it("should hide the pipe under it with the ground of the canvas", async () => {
    const { find } = await draw(branched());
    const [indicator] = await find(1);
    expect(computed(indicator, "background-color")).toBe(
      resolve("var(--pluto-gray-l0)", "background-color"),
    );
  });

  it("should stay while one line of the pipe has no data, and go when all do", async () => {
    const { find, send } = await draw(branched());
    await find(1);
    send(flows[0], 100);
    send(flows[1], 100);
    await find(1);
    send(flows[2], 100);
    await find(0);
  });

  it("should sit on a line that lost data, not on a longer one that has it", async () => {
    const { container, find, send, portOf } = await draw(branched());
    await find(1);
    send(flows[0], 100);
    send(flows[1], 100);
    const { x } = portOf("middle", "3");
    await vi.waitFor(() => {
      const indicator = container.querySelector(INDICATOR);
      expect(indicator).not.toBeNull();
      expect(Math.abs(centerOf(indicator!).x - x)).toBeLessThan(1);
    });
  });

  it("should show the stale badge of a line that stopped", async () => {
    const { nodes } = inline("check_valve");
    const quick = { stalenessTimeout: TimeSpan.SECOND.nanoseconds };
    const { find, send } = await draw({
      nodes,
      edges: [
        line("short", ["left", "2"], ["middle", "1"], flows[0], quick),
        line("long", ["middle", "2"], ["right", "1"], flows[1], quick),
      ],
    });
    await find(1);
    send(flows[0], 100);
    send(flows[1], 100);
    await find(0);
    const [indicator] = await find(1);
    expect(indicator.querySelectorAll('[aria-label="Stale"]')).toHaveLength(1);
    expect(indicator.querySelector('[aria-label="Unknown"]')).toBeNull();
  });

  describe("deleted channel", () => {
    const createDeleted = async (): Promise<channel.Key> => {
      const { key } = await client.channels.create({
        name: `gone_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      await client.channels.delete(key);
      return key;
    };

    const badgesOf = (indicator: Element): Array<string | null> =>
      [...indicator.querySelectorAll('[role="img"]')].map((el) =>
        el.getAttribute("aria-label"),
      );

    it("should show one badge, and no text", async () => {
      const { nodes } = inline("check_valve");
      const { find } = await draw({
        nodes,
        edges: [line("long", ["middle", "2"], ["right", "1"], await createDeleted())],
      });
      const [indicator] = await find(1);
      expect(badgesOf(indicator)).toEqual(["Deleted channel"]);
      expect(indicator.textContent).toBe("");
    });

    it("should show beside the problem of another line of the pipe", async () => {
      const { nodes } = inline("check_valve");
      const { find } = await draw({
        nodes,
        edges: [
          line("short", ["left", "2"], ["middle", "1"], flows[0]),
          line("long", ["middle", "2"], ["right", "1"], await createDeleted()),
        ],
      });
      const [indicator] = await find(1);
      await expect
        .poll(() => badgesOf(indicator))
        .toEqual(["Deleted channel", "Unknown"]);
    });
  });

  describe("beside a symbol that lost data", () => {
    const states = (): schematic.SymbolNodeConfig["states"] => [
      schematic.stateBindingZ.parse({
        key: "active",
        source: { type: "channel", key: flows[3] },
      }),
    ];

    it("should show no indicator on a short pipe", async () => {
      const { container, find } = await draw({
        nodes: [
          symbol("left", "valve", 0, 0, { states: states() }),
          symbol("right", "valve", 80, 0),
          symbol("far", "valve", 480, 0),
        ],
        edges: [
          line("stub", ["left", "2"], ["right", "1"], flows[0]),
          line("long", ["right", "2"], ["far", "1"], flows[1]),
        ],
      });
      const [indicator] = await find(1);
      const right = container.querySelector('.react-flow__node[data-id="right"]')!;
      expect(centerOf(indicator).x).toBeGreaterThan(centerOf(right).x);
    });

    it("should show the indicator of a long pipe", async () => {
      const { nodes, edges } = inline("check_valve");
      const { find } = await draw({
        nodes: [symbol("left", "valve", 0, 0, { states: states() }), ...nodes.slice(1)],
        edges,
      });
      await find(1);
    });
  });

  it("should show the indicator of a short pipe beside a control with no channel", async () => {
    const { container, find } = await draw({
      nodes: [
        {
          key: "left",
          name: "Abort",
          position: xy.ZERO,
          config: { variant: "button" },
        },
        symbol("right", "valve", 90, 0),
      ],
      edges: [line("stub", ["left", "2"], ["right", "1"], flows[0])],
    });
    await find(1);
    expect(container.querySelector('[aria-label="No channel set"]')).not.toBeNull();
  });

  it("should show the indicator of a short pipe between symbols with no problem", async () => {
    const { find } = await draw({
      nodes: [symbol("left", "valve", 0, 0), symbol("right", "valve", 80, 0)],
      edges: [line("stub", ["left", "2"], ["right", "1"], flows[0])],
    });
    await find(1);
  });

  it("should fade only when each line of its pipe does", async () => {
    const { find, setFocus } = await draw(branched());
    const [indicator] = await find(1);
    expect(computed(indicator, "filter")).toBe("none");
    await setFocus(new Set(["left"]));
    await vi.waitFor(() => expect(computed(indicator, "filter")).toContain("url("));
    await setFocus(new Set(["branch"]));
    await vi.waitFor(() => expect(computed(indicator, "filter")).toBe("none"));
  });

  it("should say why the data is lost under the pointer", async () => {
    const { find, causes } = await draw(branched());
    const [indicator] = await find(1);
    // A tooltip opens only as the pointer enters, so the causes must be there first.
    await causes();
    await userEvent.hover(indicator);
    await expect.element(page.getByText("No data yet")).toBeVisible();
  });

  it("should let a press through to the pipe while editing", async () => {
    const { find } = await draw(branched(), { editable: true });
    const [indicator] = await find(1);
    indicator.scrollIntoView({ inline: "center" });
    const { x, y } = centerOf(indicator);
    const pressed = document.elementFromPoint(x, y);
    expect(pressed).not.toBeNull();
    expect(pressed?.closest(INDICATOR)).toBeNull();
  });
});
