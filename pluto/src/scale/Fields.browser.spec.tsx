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
    inputUnit: "V",
    outputUnit: "psi",
    curve: {
      type: "map",
      preScaled: { lower: 0.5, upper: 4.5 },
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
    return await screen.findByLabelText("Unit of the value");
  };

  it("should save the unit and the points of the scale", async () => {
    const key = await createScale();
    const unit = await renderFields(key);
    for (const [el, value] of [
      [unit, "bar"],
      [screen.getByLabelText("Value at point 2"), "35"],
    ] as const) {
      fireEvent.focus(el);
      fireEvent.change(el, { target: { value } });
      fireEvent.blur(el);
    }
    await waitFor(async () => {
      const { outputUnit, curve } = await stored(key);
      expect(outputUnit).toBe("bar");
      expect(curve).toEqual({
        type: "map",
        preScaled: { lower: 0.5, upper: 4.5 },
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

  it("should leave out the unit of the reading, which the input gives", async () => {
    await renderFields(await createScale());
    expect(screen.queryByLabelText("Unit of the reading")).toBeNull();
  });

  it("should put the unit under the kind before it is too narrow to read", async () => {
    const unit = await renderFields(await createScale());
    const kind = screen.getByRole("button", { name: /^Scale by/ });
    const top = (el: HTMLElement): number => el.getBoundingClientRect().top;
    expect(top(unit)).toBeLessThan(kind.getBoundingClientRect().bottom);
    document.body.style.width = "200px";
    onTestFinished(() => document.body.style.removeProperty("width"));
    await waitFor(() =>
      expect(top(unit)).toBeGreaterThanOrEqual(kind.getBoundingClientRect().bottom),
    );
  });

  it("should focus the unit of a scale that the user just created", async () => {
    const unit = await renderFields(await createScale(), { autoFocus: true });
    expect(document.activeElement).toBe(unit);
  });
});
