// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, deep, id, uuid } from "@synnaxlabs/x";
import { fireEvent, render, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Project } from "@/project";
import { Node } from "@/schematic/node";
import { OffPageReference } from "@/schematic/node/general/offPageReference";
import { createAsyncSynnaxWrapper, createSynnaxWrapper, renderForm } from "@/testutil";

const path = deep.path<schematic.OffPageReferenceNodeConfig>();

const CONFIG_Z = schematic.offPageReferenceNodeConfigZ;

const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);

const SynnaxWrapper = createSynnaxWrapper({ client: null });

const FormWrapper = ({ children }: PropsWithChildren): ReactElement => {
  const methods = Form.use<typeof CONFIG_Z>({
    values: Node.createConfig({ variant: "off_page_reference" }),
    schema: CONFIG_Z,
  });
  return (
    <SynnaxWrapper>
      <Form.Form<typeof CONFIG_Z> {...methods}>{children}</Form.Form>
    </SynnaxWrapper>
  );
};

describe("OffPageReferenceForm", () => {
  it("should render the form with label, page, and click mode fields", () => {
    const { getByText } = render(
      <FormWrapper>
        <OffPageReference.spec.Form />
      </FormWrapper>,
    );
    expect(getByText("Label")).toBeDefined();
    expect(getByText("Text")).toBeDefined();
    expect(getByText("Page")).toBeDefined();
    expect(getByText("Click mode")).toBeDefined();
  });

  it("should not offer to hide the label, which is the face of the reference", () => {
    const { queryByText } = render(
      <FormWrapper>
        <OffPageReference.spec.Form />
      </FormWrapper>,
    );
    expect(queryByText("Show")).toBeNull();
  });

  it("should render single and double click mode buttons", () => {
    const { getByText } = render(
      <FormWrapper>
        <OffPageReference.spec.Form />
      </FormWrapper>,
    );
    expect(getByText("Single")).toBeDefined();
    expect(getByText("Double")).toBeDefined();
  });

  it("should render color control", () => {
    const { getByText } = render(
      <FormWrapper>
        <OffPageReference.spec.Form />
      </FormWrapper>,
    );
    expect(getByText("Fill")).toBeDefined();
  });

  it.each([
    { reads: "on the page", key: "", shown: LIGHT.colors.text },
    { reads: "on the fill", key: uuid.create(), shown: LIGHT.colors.gray.l0 },
  ])("should show an Auto label color that reads $reads", ({ key, shown }) => {
    const { container } = renderForm(
      <OffPageReference.spec.Form />,
      Node.createConfig({
        variant: "off_page_reference",
        page: { type: "schematic", key },
        fillColor: { type: "fixed", value: LIGHT.colors.primary.z },
      }),
      CONFIG_Z,
      SynnaxWrapper,
    );
    const swatch = container.querySelector<HTMLElement>(
      ".pluto-text-look__color .lyra-color-swatch",
    );
    expect(swatch?.style.getPropertyValue("--pluto-swatch-color")).toBe(
      color.cssString(shown),
    );
  });

  interface PageFormFixtureArgs {
    targetType?: "schematic" | "lineplot";
    initialPage?: (targetKey: string) => schematic.Page | undefined;
  }

  const createPageFormFixture = async ({
    targetType = "lineplot",
    initialPage = () => undefined,
  }: PageFormFixtureArgs = {}) => {
    const client = createTestClient();
    const SynnaxWrapper = await createAsyncSynnaxWrapper({ client });
    const proj = await client.projects.create({ name: `off_page_form ${id.create()}` });
    const source = await client.schematics.create({
      project: proj.key,
      name: "source",
    });
    const targetName = `target_${uuid.create().slice(0, 8)}`;
    const target =
      targetType === "schematic"
        ? await client.schematics.create({ project: proj.key, name: targetName })
        : await client.linePlots.create({ project: proj.key, name: targetName });
    const initialColor = { type: "fixed", value: "#000000" };
    let methods: Form.UseReturn<typeof CONFIG_Z> | undefined;
    const Wrapper = ({ children }: PropsWithChildren): ReactElement => {
      const values = CONFIG_Z.parse({
        variant: "off_page_reference",
        label: { text: "Test Label" },
        fillColor: initialColor,
        page: initialPage(target.key),
      });
      methods = Form.use<typeof CONFIG_Z>({ values, schema: CONFIG_Z });
      return (
        <SynnaxWrapper>
          <Project.DocumentProvider value={proj.key}>
            <Form.Form<typeof CONFIG_Z> {...methods}>{children}</Form.Form>
          </Project.DocumentProvider>
        </SynnaxWrapper>
      );
    };
    const rendered = render(
      <Wrapper>
        <OffPageReference.spec.Form schematicKey={source.key} />
      </Wrapper>,
    );
    const getMethods = (): Form.UseReturn<typeof CONFIG_Z> => {
      if (methods == null) throw new Error("form did not mount");
      return methods;
    };
    const getColor = (): string =>
      JSON.stringify(getMethods().get(path.fillColor).value);
    return { ...rendered, target, targetName, getMethods, getColor };
  };

  it("should select the entry for a schematic page", async () => {
    const { getByText, targetName } = await createPageFormFixture({
      targetType: "schematic",
      initialPage: (key) => ({ type: "schematic", key }),
    });
    await waitFor(() => expect(getByText(targetName)).toBeDefined());
  });

  it("should select the entry for a line plot page", async () => {
    const { getByText, targetName } = await createPageFormFixture({
      initialPage: (key) => ({ type: "lineplot", key }),
    });
    await waitFor(() => expect(getByText(targetName)).toBeDefined());
  });

  it("should write a typed page and recolor when a page is first selected", async () => {
    const { getByText, findByText, getMethods, getColor, target, targetName } =
      await createPageFormFixture();
    const before = getColor();
    fireEvent.click(getByText("Select page"));
    fireEvent.click(await findByText(targetName));
    await waitFor(() =>
      expect(getMethods().get(path.page).value).toEqual({
        type: "lineplot",
        key: target.key,
      }),
    );
    expect(getColor()).not.toBe(before);
  });

  it("should offer a global page, and say that it is global", async () => {
    const shared = await createTestClient().linePlots.create({ name: id.create() });
    const { getByText, findByText, getByRole } = await createPageFormFixture();
    fireEvent.click(getByText("Select page"));
    await findByText(shared.name);
    const option = getByRole("option", { name: new RegExp(shared.name) });
    expect(option.textContent).toMatch(/Global$/);
  });

  it("should name a stored page of another project until the user picks another", async () => {
    const client = createTestClient();
    const other = await client.projects.create({ name: `other ${id.create()}` });
    const stored = await client.linePlots.create({
      project: other.key,
      name: `stored_${id.create()}`,
    });
    const { findByText, findByRole, queryByText, queryByRole, targetName } =
      await createPageFormFixture({
        initialPage: () => ({ type: "lineplot", key: stored.key }),
      });
    fireEvent.click(await findByText(stored.name));
    const option = await findByRole("option", { name: new RegExp(stored.name) });
    expect(option.textContent).not.toMatch(/Global$/);
    fireEvent.click(await findByText(targetName));
    await waitFor(() => expect(queryByText(stored.name)).toBeNull());
    fireEvent.click(await findByText(targetName));
    await findByRole("option", { name: new RegExp(targetName) });
    expect(queryByRole("option", { name: new RegExp(stored.name) })).toBeNull();
  });

  it("should not recolor when replacing an existing page", async () => {
    const { getByText, findByText, getMethods, getColor, target, targetName } =
      await createPageFormFixture({
        initialPage: () => ({ type: "schematic", key: uuid.create() }),
      });
    const before = getColor();
    fireEvent.click(getByText("Select page"));
    fireEvent.click(await findByText(targetName));
    await waitFor(() =>
      expect(getMethods().get(path.page).value).toEqual({
        type: "lineplot",
        key: target.key,
      }),
    );
    expect(getColor()).toBe(before);
  });

  it("should clear the page and keep the color when cleared", async () => {
    const { findByLabelText, getMethods, getColor, targetName } =
      await createPageFormFixture({
        initialPage: (key) => ({ type: "lineplot", key }),
      });
    const before = getColor();
    fireEvent.click(await findByLabelText(`Clear ${targetName}`));
    await waitFor(() =>
      expect(getMethods().get(path.page).value).toEqual({ type: "lineplot", key: "" }),
    );
    expect(getColor()).toBe(before);
  });
});
