// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type enumeration, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, beforeEach, describe, expect, it, type Mock, vi } from "vitest";
import type { z } from "zod";

import { Enumeration } from "@/enumeration";
import { Form } from "@/schematic/node/common/form";
import { createAsyncSynnaxWrapper, renderForm } from "@/testutil";

const path = deep.path<schematic.StateIndicatorNodeConfig>();

const client = createTestClient();

// The entries a new enumeration starts with: one blank entry.
const BLANK = [expect.objectContaining({ name: "", value: 0, abnormal: false })];

describe("Form.EnumerationField", () => {
  // Stands in for the Console's name modal, which creates the enumeration on Create.
  let prompt: Mock<Enumeration.CreatePrompt>;
  beforeEach(() => {
    prompt = vi.fn(
      async ({ entries }) =>
        (await client.enumerations.create({ name: `Created ${id.create()}`, entries }))
          .key,
    );
  });
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    const Base = await createAsyncSynnaxWrapper({ client });
    wrapper = ({ children }) => (
      <Base>
        <Triggers.Provider>
          <Enumeration.CreatePromptProvider value={(params) => prompt(params)}>
            {children}
          </Enumeration.CreatePromptProvider>
        </Triggers.Provider>
      </Base>
    );
  });

  const renderStates = (
    config: Partial<z.input<typeof schematic.stateIndicatorNodeConfigZ>> = {},
  ) =>
    renderForm(
      <Form.EnumerationField
        path={path.enumeration}
        label={path.label.label}
        symbolName="State indicator"
      />,
      schematic.stateIndicatorNodeConfigZ.parse({
        variant: "state_indicator",
        ...config,
      }),
      schematic.stateIndicatorNodeConfigZ,
      wrapper,
    );

  /** Waits for the node to name an enumeration other than the one it named before. */
  const created = async (
    value: ReturnType<typeof renderStates>["value"],
    before?: enumeration.Key,
  ): Promise<enumeration.Enumeration> => {
    let key: enumeration.Key | undefined;
    await waitFor(() => {
      key = value(path.enumeration) as enumeration.Key | undefined;
      if (key == null || key === before) throw new Error("expected a new enumeration");
    });
    return await client.enumerations.retrieve(key as enumeration.Key);
  };

  describe("create", () => {
    const openPicker = async (
      c: ReturnType<typeof renderStates>,
      term = "",
    ): Promise<void> => {
      fireEvent.click(await c.findByRole("button", { name: /^Enumeration/ }));
      if (term !== "")
        fireEvent.change(await c.findByPlaceholderText("Search enumerations..."), {
          target: { value: term },
        });
    };

    const createName = (term: string): string =>
      term === "" ? "New enumeration" : `Create enumeration "${term}"`;

    const openCreate = async (
      c: ReturnType<typeof renderStates>,
      term = "",
    ): Promise<void> => {
      await openPicker(c, term);
      fireEvent.click(await c.findByRole("option", { name: createName(term) }));
    };

    it("should start the name of a new enumeration with the node's label", async () => {
      const c = renderStates({ label: { label: "Pump" } });
      await openCreate(c);
      await created(c.value);
      expect(prompt).toHaveBeenCalledWith(expect.objectContaining({ name: "Pump" }));
    });

    it("should start the name with the symbol for a node with no label", async () => {
      const c = renderStates();
      await openCreate(c);
      await created(c.value);
      expect(prompt).toHaveBeenCalledWith(
        expect.objectContaining({ name: "State indicator" }),
      );
    });

    it("should name a new enumeration for a node that names one", async () => {
      const linked = await client.enumerations.create({
        name: id.create(),
        entries: [{ key: id.create(), name: "Primed", value: 0, abnormal: false }],
      });
      const c = renderStates({ enumeration: linked.key, label: { label: "Pump" } });
      await openCreate(c);
      const e = await created(c.value, linked.key);
      expect(prompt).toHaveBeenCalledWith({ name: "Pump", entries: BLANK });
      expect(e.entries).toEqual(BLANK);
    });
  });
});
