// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { CreatePromptStub } from "@/enumeration/testutil";
import { Node } from "@/schematic/node";
import { Button } from "@/schematic/node/general/button";
import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  renderForm,
  type RenderFormResult,
} from "@/testutil";

const path = deep.path<schematic.ButtonNodeConfig>();

const client = createTestClient();

describe("ButtonForm", () => {
  let wrapper: FC<PropsWithChildren>;
  let ch: channel.Channel;
  beforeAll(async () => {
    const Base = await createAsyncSynnaxWrapper({ client });
    wrapper = ({ children }) => (
      <Base>
        <CreatePromptStub>{children}</CreatePromptStub>
      </Base>
    );
    ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.UINT8,
      virtual: true,
    });
  });

  it("should unbind the command channel when it is cleared", async () => {
    const config = Node.createConfig({ variant: "button", commandChannel: ch.key });
    const { findByLabelText, value } = renderForm(
      <Button.spec.Form tab="control" onTabChange={vi.fn()} />,
      config,
      schematic.buttonNodeConfigZ,
      wrapper,
    );
    fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
    await waitFor(() => expect(value(path.commandChannel)).toBe(0));
  });

  it("should unbind the state channel when it is cleared", async () => {
    const config = Node.createConfig({ variant: "button", stateChannel: ch.key });
    const { findByLabelText, value } = renderForm(
      <Button.spec.Form tab="control" onTabChange={vi.fn()} />,
      config,
      schematic.buttonNodeConfigZ,
      wrapper,
    );
    fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
    await waitFor(() => expect(value(path.stateChannel)).toBe(0));
  });

  it("should edit the enumeration and the staleness timeout of its state", async () => {
    const { findByRole, getByText } = renderForm(
      <Button.spec.Form tab="control" onTabChange={vi.fn()} />,
      Node.createConfig({ variant: "button" }),
      schematic.buttonNodeConfigZ,
      wrapper,
    );
    expect(await findByRole("button", { name: "Enumeration" })).toBeDefined();
    expect(getByText("Staleness")).toBeDefined();
  });
});

describe("ButtonForm confirm", () => {
  const Base = createSynnaxWrapper({ client: null });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Base>
      <CreatePromptStub>{children}</CreatePromptStub>
    </Base>
  );

  const renderControl = (
    config: Partial<schematic.ButtonNodeConfig> = {},
  ): RenderFormResult =>
    renderForm(
      <Button.spec.Form tab="control" onTabChange={vi.fn()} />,
      Node.createConfig({ variant: "button", ...config }),
      schematic.buttonNodeConfigZ,
      Wrapper,
    );

  it("should be off until a user turns it on", async () => {
    const { getByLabelText, value } = renderControl();
    expect(value(path.confirmRequired)).toBe(false);
    fireEvent.click(getByLabelText("Confirm"));
    await waitFor(() => expect(value(path.confirmRequired)).toBe(true));
  });

  it("should not offer it for a momentary button", () => {
    const { queryByText } = renderControl({ mode: "momentary" });
    expect(queryByText("Mode")).not.toBeNull();
    expect(queryByText("Confirm")).toBeNull();
  });
});

describe("ButtonForm size", () => {
  const renderStyle = (config: schematic.ButtonNodeConfig): RenderFormResult =>
    renderForm(
      <Button.spec.Form tab="style" onTabChange={vi.fn()} />,
      config,
      schematic.buttonNodeConfigZ,
    );

  it.each([
    ["XS", "tiny"],
    ["S", "small"],
    ["M", "medium"],
    ["L", "large"],
    ["XL", "huge"],
  ] as const)("should set the size from %s", async (option, size) => {
    const start = size === "huge" ? "tiny" : "huge";
    const { getByText, value } = renderStyle(
      Node.createConfig({ variant: "button", size: start }),
    );
    fireEvent.click(getByText(option));
    await waitFor(() => expect(value(path.size)).toBe(size));
  });
});

describe("ButtonForm label", () => {
  const renderLabelTab = (): RenderFormResult =>
    renderForm(
      <Button.spec.Form tab="label" onTabChange={vi.fn()} />,
      Node.createConfig({ variant: "button" }),
      schematic.buttonNodeConfigZ,
      createSynnaxWrapper({ client: null }),
    );

  it("should not offer to hide the label, which is the face of the button", () => {
    const { getByText, queryByText } = renderLabelTab();
    expect(getByText("Name")).toBeDefined();
    expect(queryByText("Show")).toBeNull();
  });

  it("should keep a newline in the label", async () => {
    const { container, value } = renderLabelTab();
    const field = container.querySelector("textarea");
    if (field == null) throw new Error("expected a text area");
    fireEvent.change(field, { target: { value: "LAUNCH\nPUMP VC" } });
    await waitFor(() => expect(value(path.label.text)).toBe("LAUNCH\nPUMP VC"));
  });

  it("should set the wrap width", async () => {
    const { getByText, value } = renderLabelTab();
    const field = getByText("Wrap width").parentElement?.querySelector("input");
    if (field == null) throw new Error("expected a wrap width input");
    fireEvent.change(field, { target: { value: "80" } });
    fireEvent.blur(field);
    await waitFor(() => expect(value(path.label.maxInlineSize)).toBe(80));
  });

  it("should show the default wrap width until a user sets one", () => {
    const { getByText } = renderLabelTab();
    const field = getByText("Wrap width").parentElement?.querySelector("input");
    expect(field?.value).toBe("150");
  });

  it("should keep the wrap width when the input is cleared", async () => {
    const { getByText, value } = renderForm(
      <Button.spec.Form tab="label" onTabChange={vi.fn()} />,
      Node.createConfig({ variant: "button", label: { maxInlineSize: 80 } }),
      schematic.buttonNodeConfigZ,
      createSynnaxWrapper({ client: null }),
    );
    const field = getByText("Wrap width").parentElement?.querySelector("input");
    if (field == null) throw new Error("expected a wrap width input");
    fireEvent.change(field, { target: { value: "" } });
    fireEvent.blur(field);
    await waitFor(() => expect(field.value).toBe("80"));
    expect(value(path.label.maxInlineSize)).toBe(80);
  });

  it.each([
    ["0", 1],
    ["80.6", 81],
    ["70000", 65535],
  ])("should store a wrap width of %s as %i", async (input, stored) => {
    const { getByText, value } = renderLabelTab();
    const field = getByText("Wrap width").parentElement?.querySelector("input");
    if (field == null) throw new Error("expected a wrap width input");
    fireEvent.change(field, { target: { value: input } });
    fireEvent.blur(field);
    await waitFor(() => expect(value(path.label.maxInlineSize)).toBe(stored));
  });

  it("should set the alignment", async () => {
    const { container, value } = renderLabelTab();
    const start = container.querySelector("button#start");
    if (start == null) throw new Error("expected a start alignment button");
    fireEvent.click(start);
    await waitFor(() => expect(value(path.label.align)).toBe("start"));
  });
});
