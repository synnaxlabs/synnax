// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { id } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, Suspense } from "react";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import { Scale } from "@/scale";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const createScale = async (): Promise<scale.Key> => {
  const { key } = await client.scales.create({
    name: `scale-${id.create()}`,
    rawUnit: "V",
    scaledUnit: "psi",
    curve: {
      type: "map",
      raw: { lower: 0.5, upper: 4.5 },
      scaled: { lower: 0, upper: 500 },
    },
  });
  return key;
};

const stored = async (key: scale.Key): Promise<scale.Scale> =>
  await createTestClient().scales.retrieve(key);

interface EditorProps extends Scale.InlineFieldsProps {
  scale: scale.Key;
}

const Editor = ({ scale: key, ...rest }: EditorProps): ReactElement => {
  const { form } = Scale.useForm({ query: { key } });
  return (
    <Form.Form<typeof Scale.formSchema> {...form}>
      <Scale.InlineFields {...rest} />
    </Form.Form>
  );
};

describe("Scale.InlineFields", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const renderFields = async (
    key: scale.Key,
    props: Scale.InlineFieldsProps = {},
  ): Promise<HTMLElement> => {
    await act(async () => {
      render(
        <Suspense>
          <Editor scale={key} {...props} />
        </Suspense>,
        { wrapper },
      );
    });
    return await screen.findByLabelText("Scaled unit");
  };

  it("should save the unit and the points of the scale", async () => {
    const key = await createScale();
    const unit = await renderFields(key);
    for (const [el, value] of [
      [unit, "bar"],
      [screen.getByLabelText("Scaled at point 2"), "35"],
    ] as const) {
      fireEvent.focus(el);
      fireEvent.change(el, { target: { value } });
      fireEvent.blur(el);
    }
    await waitFor(async () => {
      const { scaledUnit, curve } = await stored(key);
      expect(scaledUnit).toBe("bar");
      expect(curve).toEqual({
        type: "map",
        raw: { lower: 0.5, upper: 4.5 },
        scaled: { lower: 0, upper: 35 },
      });
    });
  });

  it("should keep the same line when the user picks another kind", async () => {
    const key = await createScale();
    await renderFields(key);
    fireEvent.click(screen.getByRole("button", { name: /^Scale by/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Linear" }));
    expect(await screen.findByLabelText("Slope")).toBeTruthy();
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "linear",
        slope: 125,
        offset: -62.5,
      }),
    );
  });

  it("should leave out the raw unit, which the input gives", async () => {
    await renderFields(await createScale());
    expect(screen.queryByLabelText("Raw unit")).toBeNull();
  });

  it("should save the raw unit when nobody knows the unit of the input", async () => {
    const key = await createScale();
    await renderFields(key, { rawUnitUnknown: true });
    const raw = screen.getByLabelText("Raw unit");
    fireEvent.focus(raw);
    fireEvent.change(raw, { target: { value: "mA" } });
    fireEvent.blur(raw);
    await waitFor(async () => {
      const { rawUnit, scaledUnit } = await stored(key);
      expect(rawUnit).toBe("mA");
      expect(scaledUnit).toBe("psi");
    });
  });

  it("should put each unit over its side of the points", async () => {
    onTestFinished(() => {
      document.body.style.removeProperty("width");
    });
    document.body.style.width = "1200px";
    const scaled = await renderFields(await createScale(), { rawUnitUnknown: true });
    const left = (el: HTMLElement): number => el.getBoundingClientRect().left;
    expect(left(screen.getByLabelText("Raw unit"))).toBeCloseTo(
      left(screen.getByLabelText("Raw at point 1")),
    );
    expect(left(scaled)).toBeCloseTo(left(screen.getByLabelText("Scaled at point 1")));
  });

  it("should wrap the units where it wraps the points", async () => {
    onTestFinished(() => {
      document.body.style.removeProperty("width");
    });
    document.body.style.width = "1200px";
    const scaled = await renderFields(await createScale(), { rawUnitUnknown: true });
    const isUnder = (el: HTMLElement, other: HTMLElement): boolean =>
      el.getBoundingClientRect().top >= other.getBoundingClientRect().bottom;
    const wrapped = (): boolean[] => [
      isUnder(scaled, screen.getByLabelText("Raw unit")),
      isUnder(
        screen.getByLabelText("Scaled at point 1"),
        screen.getByLabelText("Raw at point 1"),
      ),
    ];
    expect(wrapped()).toEqual([false, false]);
    document.body.style.width = "200px";
    await waitFor(() => expect(wrapped()).toEqual([true, true]));
  });

  it("should put the unit under the kind before it is too narrow to read", async () => {
    onTestFinished(() => {
      document.body.style.removeProperty("width");
    });
    document.body.style.width = "1200px";
    const unit = await renderFields(await createScale());
    const kind = screen.getByRole("button", { name: /^Scale by/ });
    const isUnder = (): boolean =>
      unit.getBoundingClientRect().top >= kind.getBoundingClientRect().bottom;
    expect(isUnder()).toBe(false);
    document.body.style.width = "400px";
    await waitFor(() => expect(isUnder()).toBe(true));
  });

  it("should focus the unit of a scale that the user just created", async () => {
    const unit = await renderFields(await createScale(), { autoFocus: true });
    expect(document.activeElement).toBe(unit);
  });

  it("should focus the raw unit first when nobody knows the unit of the input", async () => {
    await renderFields(await createScale(), { autoFocus: true, rawUnitUnknown: true });
    expect(document.activeElement).toBe(screen.getByLabelText("Raw unit"));
  });
});
