// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { color, deep } from "@synnaxlabs/x";
import { fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Color } from "@/color";
import { createAsyncSynnaxWrapper, createSynnaxWrapper, renderForm } from "@/testutil";
import { Readout } from "@/vis/readout";

const client = createTestClient();

const schema = z.object({ redline: color.scaleZ });
const path = deep.path<z.infer<typeof schema>>();

describe("Readout.RedlineForm", () => {
  it("should color the band after warning and error with the first series color", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Color.useSeriesValues(), { wrapper });
    await waitFor(() => expect(result.current.length).toBeGreaterThan(0));
    const { value } = renderForm(
      <Readout.RedlineForm path={path.redline} />,
      { redline: { bands: [], smooth: false } },
      schema,
      wrapper,
    );
    const add = screen.getByRole("button", { name: "Add band" });
    for (let i = 0; i < 3; i++) fireEvent.click(add);
    await waitFor(() => {
      const bands = color.scaleZ.shape.bands.parse(value(path.redline.bands));
      expect(bands).toHaveLength(3);
      expect(color.equals(bands[2].color, result.current[0])).toBe(true);
    });
  });

  it("should mark a band as normal", () => {
    const { value } = renderForm(
      <Readout.RedlineForm path={path.redline} />,
      { redline: { bands: [], smooth: false } },
      schema,
      createSynnaxWrapper({ client: null }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Add band" }));
    const [added] = color.scaleZ.shape.bands.parse(value(path.redline.bands));
    expect(added.normal).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Normal" }));
    const [marked] = color.scaleZ.shape.bands.parse(value(path.redline.bands));
    expect(marked).toEqual({ ...added, normal: true });
  });
});

describe("Readout.RedlineSections", () => {
  const renderSections = (props: Omit<Readout.RedlineSectionsProps, "path">) =>
    renderForm(
      <Form.Sections x>
        <Readout.RedlineSections path={path.redline} {...props} />
      </Form.Sections>,
      { redline: { bands: [], smooth: false } },
      schema,
      createSynnaxWrapper({ client: null }),
    );

  const pressed = () =>
    ["Steps", "Smooth"].map((name) =>
      screen.getByRole("button", { name }).getAttribute("aria-pressed"),
    );

  it("should select the stored transition", () => {
    renderSections({});
    expect(pressed()).toEqual(["true", "false"]);
  });

  it("should select no transition when the transitions differ", () => {
    renderSections({ smoothMixed: true });
    expect(pressed()).toEqual(["false", "false"]);
  });

  it("should store a transition that is picked when the transitions differ", () => {
    const { value } = renderSections({ smoothMixed: true });
    fireEvent.click(screen.getByRole("button", { name: "Smooth" }));
    expect(value(path.redline.smooth)).toBe(true);
  });

  it("should show the actions of each section in its header", () => {
    renderSections({ bandsActions: "2 of 3", optionsActions: "1 of 3" });
    const headers = ["2 of 3", "1 of 3"].map(
      (text) =>
        screen.getByText(text).closest(".lyra-form-section__header")?.textContent,
    );
    expect(headers).toEqual(["Bands2 of 3", "Options1 of 3"]);
  });
});
