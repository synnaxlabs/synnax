// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, DataType, table, text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { color as xcolor, deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, screen, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";

import { Cell } from "@/table/cells";
import { TestCell } from "@/table/cells/testutil";
import { createAsyncSynnaxWrapper, renderForm } from "@/testutil";
import type { text as aetherText } from "@/text/aether";
import { pickStyle } from "@/text/testutil";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stringValue } from "@/vis/stringValue/aether";
import { value as aetherValue } from "@/vis/value/aether";

const client = createTestClient();

// The last look that each stubbed Aether component received.
const looks = new Map<string, aetherText.Look>();

const REGISTRY = {
  ...stalenessTest.createRegistry(aetherValue.Value.TYPE, aetherValue.Value.z, (s) =>
    looks.set("number", s.look),
  ),
  ...stalenessTest.createRegistry(
    stringValue.StringValue.TYPE,
    stringValue.StringValue.z,
    (s) => looks.set("text", s.look),
  ),
};

const SHOWN = "TK-101";

interface Drawn {
  size: number;
  weight: number;
  color: string | undefined;
}

const onCanvas = (key: string) => (): Drawn | undefined => {
  const look = looks.get(key);
  if (look == null) return undefined;
  const { size, weight, color } = look;
  return {
    size,
    weight,
    color: color == null ? undefined : resolve(xcolor.hex(color)),
  };
};

const inPage = (): Drawn => {
  const el = screen.getByText(SHOWN, { ignore: "input, textarea" });
  return {
    size: Number.parseFloat(computed(el, "font-size")),
    weight: Number(computed(el, "font-weight")),
    color: computed(el, "color"),
  };
};

const root = deep.path<table.CellConfig>();
const styled = deep.path<table.TextCellConfig>();

const RED: color.Ref = { type: "fixed", value: xcolor.construct("#ff0000") };
const BLUE: color.Ref = { type: "fixed", value: xcolor.construct("#0000ff") };

describe("Cell text styles", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: REGISTRY,
      telemFactories: [],
    });
  });

  beforeEach(() => looks.clear());

  const createStyle = async (color?: color.Ref): Promise<text.Style> =>
    await client.textStyles.create({
      name: uniqueName("style"),
      size: 23,
      weight: 600,
      color,
    });

  const renderCell = (config: table.CellConfig) => {
    const { Form: CellForm } = Cell.resolveSpec(config.variant);
    const Element = (): ReactElement | null => {
      const config = Form.useFieldValue(root);
      if (config == null) return null;
      return (
        <table>
          <tbody>
            <tr>
              <TestCell config={config} />
            </tr>
          </tbody>
        </table>
      );
    };
    return renderForm(
      <>
        <CellForm tab="style" onTabChange={() => {}} />
        <Element />
      </>,
      config,
      table.cellConfigZ,
      wrapper,
    );
  };

  const createTextChannel = async (): Promise<number> => {
    const { key } = await client.channels.create({
      name: uniqueName("text"),
      dataType: DataType.STRING,
      virtual: true,
    });
    return key;
  };

  it.each<[string, () => Promise<table.CellConfig>, () => Drawn | undefined]>([
    ["text", async () => ({ ...Cell.defaultConfig("text"), value: SHOWN }), inPage],
    ["a number", async () => Cell.defaultConfig("readout"), onCanvas("number")],
    [
      "the text of a channel",
      async () => ({
        ...Cell.defaultConfig("readout"),
        channel: await createTextChannel(),
      }),
      onCanvas("text"),
    ],
  ])(
    "should draw %s in a picked style, and in each edit of it",
    async (_, createConfig, drawn) => {
      const style = await createStyle(RED);
      const { value } = renderCell(await createConfig());
      await pickStyle("Style", style.name);
      expect(value(styled.textStyle)).toEqual({ type: "named", key: style.key });
      await waitFor(() =>
        expect(drawn()).toEqual({ size: 23, weight: 600, color: resolve("#ff0000") }),
      );
      await act(async () => {
        await client.textStyles.dispatch(style.key, [
          text.set({ path: ["size"], value: 31 }),
          text.set({ path: ["weight"], value: 400 }),
          text.set({ path: ["color"], value: BLUE }),
        ]);
      });
      await waitFor(() =>
        expect(drawn()).toEqual({ size: 31, weight: 400, color: resolve("#0000ff") }),
      );
    },
  );

  describe("on a fill", () => {
    const renderText = async (
      fill: xcolor.Crude,
      { styleColor, textColor }: Partial<Record<"styleColor" | "textColor", color.Ref>>,
    ): Promise<Drawn["color"]> => {
      const { key } = await createStyle(styleColor);
      const textStyle: text.Ref = { type: "named", key };
      const { unmount } = render(
        <table>
          <tbody>
            <tr>
              <TestCell
                config={{ variant: "text", value: SHOWN, textStyle, textColor }}
                fill={xcolor.construct(fill)}
              />
            </tr>
          </tbody>
        </table>,
        { wrapper },
      );
      await waitFor(() => expect(inPage().size).toBe(23));
      const { color } = inPage();
      unmount();
      return color;
    };

    it("should suit text of no color to the fill", async () => {
      const onDark = await renderText("#000000", {});
      const onLight = await renderText("#ffffff", {});
      expect(onDark).not.toEqual(onLight);
    });

    it("should keep the color of the style", async () => {
      expect(await renderText("#000000", { styleColor: RED })).toEqual(
        resolve("#ff0000"),
      );
      expect(await renderText("#ffffff", { styleColor: RED })).toEqual(
        resolve("#ff0000"),
      );
    });

    it("should put the color of the cell over the color of the style", async () => {
      const color = await renderText("#000000", { styleColor: RED, textColor: BLUE });
      expect(color).toEqual(resolve("#0000ff"));
    });
  });
});
