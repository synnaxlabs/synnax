// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep, id } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it } from "vitest";
import * as z from "zod";

import { Color } from "@/color";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const schema = z.object({ fill: color.refZ.optional() });
const path = deep.path<z.infer<typeof schema>>();

// React gives a DOM node new props only when the component that draws it renders.
const renderedProps = (el: HTMLElement): unknown => {
  const key = Object.keys(el).find((k) => k.startsWith("__reactProps$"));
  if (key == null) throw new Error("the element has no React props");
  return (el as unknown as Record<string, unknown>)[key];
};

describe("Color picker", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  it("should render only the swatch of a renamed color", async () => {
    const palette = await client.groups.create({
      scope: "color",
      name: `palette-${id.create()}`,
    });
    const [renamed, kept] = await client.colors.create(
      ["#00FF00", "#0000FF"].map((light) => ({
        name: `color-${id.create()}`,
        light,
        group: palette.key,
      })),
    );
    const Harness = (): ReactElement => {
      const methods = Form.use<typeof schema>({ values: {}, schema });
      return (
        <Form.Form<typeof schema> {...methods}>
          <Color.Field path={path.fill} fallback="#000000" />
        </Form.Form>
      );
    };
    let container!: HTMLElement;
    await act(async () => {
      ({ container } = render(<Harness />, { wrapper }));
    });
    const trigger = container.querySelector<HTMLElement>(".lyra-color-swatch");
    if (trigger == null) throw new Error("no swatch rendered");
    fireEvent.click(trigger);
    const keptSwatch = await screen.findByRole("button", { name: kept.name });
    const before = renderedProps(keptSwatch);
    const name = `renamed-${id.create()}`;
    await client.colors.dispatch(
      renamed.key,
      color.set({ path: ["name"], value: name }),
    );
    expect(await screen.findByRole("button", { name })).toBeTruthy();
    expect(renderedProps(keptSwatch)).toBe(before);
  });
});
