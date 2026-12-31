// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, schematic, text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Haul } from "@synnaxlabs/lyra/haul";
import { computed } from "@synnaxlabs/lyra/styletest";
import { color as xcolor, deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen, waitFor } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { srgb } from "@/schematic/testutil";
import { createAsyncSynnaxWrapper, renderForm } from "@/testutil";
import type { text as aetherText } from "@/text/aether";
import { pickStyle } from "@/text/testutil";
import type { Properties } from "@/vis/properties";
import { scale } from "@/vis/scale/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stringValue } from "@/vis/stringValue/aether";
import { value as aetherValue } from "@/vis/value/aether";

const client = createTestClient();

// The last look that each stubbed Aether component received.
const looks = new Map<string, aetherText.Look>();

const REGISTRY = {
  ...stalenessTest.createRegistry(aetherValue.Value.TYPE, aetherValue.Value.z, (s) =>
    looks.set("value", s.look),
  ),
  ...stalenessTest.createRegistry(
    stringValue.StringValue.TYPE,
    stringValue.StringValue.z,
    (s) => looks.set("string value", s.look),
  ),
  ...stalenessTest.createRegistry(scale.Scale.TYPE, scale.Scale.z, (s) =>
    looks.set("scale", s.look),
  ),
};

const SHOWN = "TK-101";

interface Drawn {
  size: number;
  weight: number;
  color: number[] | undefined;
}

const onCanvas = (key: string) => (): Drawn | undefined => {
  const look = looks.get(key);
  if (look == null) return undefined;
  const { size, weight, color } = look;
  return { size, weight, color: color == null ? undefined : srgb(xcolor.hex(color)) };
};

const inPage = (): Drawn => {
  const el = screen.getByText(SHOWN, { ignore: "input, textarea" });
  return {
    size: Number.parseFloat(computed(el, "font-size")),
    weight: Number(computed(el, "font-weight")),
    color: srgb(computed(el, "color")),
  };
};

interface Entry {
  config: schematic.NodeConfig;
  /** The tab that holds the fields. */
  tab?: Properties.TabKey;
  /** The label of the field that picks the style. */
  field: string;
  /** Where the config holds the style. */
  path: deep.Target<text.Ref>;
  drawn: () => Drawn | undefined;
}

const LABEL = { text: SHOWN };

const root = deep.path<schematic.NodeConfig>();
const labeled = deep.path<schematic.TankNodeConfig>();

const ENTRIES: Array<[string, Entry]> = [
  [
    "the label of a symbol",
    {
      config: Node.createConfig({ variant: "tank", label: LABEL }),
      tab: "label",
      field: "Style",
      path: labeled.label.textStyle,
      drawn: inPage,
    },
  ],
  [
    "a text box",
    {
      config: Node.createConfig({ variant: "text_box", value: SHOWN }),
      field: "Style",
      path: labeled.textStyle,
      drawn: inPage,
    },
  ],
  [
    "a page reference",
    {
      config: Node.createConfig({ variant: "off_page_reference", label: LABEL }),
      field: "Style",
      path: labeled.label.textStyle,
      drawn: inPage,
    },
  ],
  [
    "a readout",
    {
      config: Node.createConfig({ variant: "readout" }),
      tab: "style",
      field: "Style",
      path: labeled.textStyle,
      drawn: onCanvas("value"),
    },
  ],
  [
    "the numbers of a scale",
    {
      config: Node.createConfig({ variant: "scale" }),
      tab: "style",
      field: "Text style",
      path: labeled.textStyle,
      drawn: onCanvas("scale"),
    },
  ],
  [
    "the numbers of the scale in a tank",
    {
      config: Node.createConfig({ variant: "tank", channel: 1, scaleVisible: true }),
      tab: "fill",
      field: "Text style",
      path: labeled.textStyle,
      drawn: onCanvas("scale"),
    },
  ],
];

const RED: color.Ref = { type: "fixed", value: xcolor.construct("#ff0000") };
const BLUE: color.Ref = { type: "fixed", value: xcolor.construct("#0000ff") };

describe("Schematic text styles", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: REGISTRY,
      telemFactories: [],
    });
  });

  beforeEach(() => looks.clear());

  const renderElement = ({ config, tab }: Entry) => {
    const spec = Node.resolveSpec(config.variant);
    const Element = (): ReactElement | null => {
      const config = Form.useFieldValue(root);
      if (config == null) return null;
      return (
        <spec.Node
          nodeKey="n1"
          name=""
          selected={false}
          config={config}
          onNameChange={() => {}}
          onConfigChange={() => {}}
        />
      );
    };
    return renderForm(
      <ReactFlowProvider>
        <Haul.Provider>
          <spec.Form tab={tab} onTabChange={() => {}} />
          <Element />
        </Haul.Provider>
      </ReactFlowProvider>,
      config,
      schematic.nodeConfigZ,
      wrapper,
    );
  };

  it.each(ENTRIES)(
    "should draw %s in a picked style, and in each edit of it",
    async (_, entry) => {
      const style = await client.textStyles.create({
        name: uniqueName("style"),
        size: 23,
        weight: 600,
        color: RED,
      });
      const { value } = renderElement(entry);
      await pickStyle(entry.field, style.name);
      expect(value(entry.path)).toEqual({ type: "named", key: style.key });
      await waitFor(() =>
        expect(entry.drawn()).toEqual({
          size: 23,
          weight: 600,
          color: srgb("#ff0000"),
        }),
      );
      await act(async () => {
        await client.textStyles.dispatch(style.key, [
          text.set({ path: ["size"], value: 31 }),
          text.set({ path: ["weight"], value: 400 }),
          text.set({ path: ["color"], value: BLUE }),
        ]);
      });
      await waitFor(() =>
        expect(entry.drawn()).toEqual({
          size: 31,
          weight: 400,
          color: srgb("#0000ff"),
        }),
      );
    },
  );
});
