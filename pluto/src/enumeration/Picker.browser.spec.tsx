// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration, Synnax } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { id } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  type RenderResult,
  waitFor,
} from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useState } from "react";
import { beforeAll, beforeEach, describe, expect, it, type Mock, vi } from "vitest";
import { page } from "vitest/browser";

import { Enumeration } from "@/enumeration";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

// The entries a new enumeration starts with: one blank entry.
const BLANK = [expect.objectContaining({ name: "", value: 0, abnormal: false })];

describe("Enumeration.Picker", () => {
  // Stands in for the Console's name modal, which creates the enumeration on Create.
  let prompt: Mock<Enumeration.CreatePrompt>;
  beforeEach(() => {
    prompt = vi.fn(
      async ({ entries }) =>
        (await client.enumerations.create({ name: `Created ${id.create()}`, entries }))
          .key,
    );
  });
  const createWrapper = async (as: Synnax = client): Promise<FC<PropsWithChildren>> => {
    const Base = await createAsyncSynnaxWrapper({ client: as });
    return ({ children }) => (
      <Base>
        <Triggers.Provider>
          <Enumeration.CreatePromptProvider value={(params) => prompt(params)}>
            {children}
          </Enumeration.CreatePromptProvider>
        </Triggers.Provider>
      </Base>
    );
  };
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createWrapper();
  });

  interface Rendered extends RenderResult {
    /** @returns the enumeration that the picker names. */
    value: () => enumeration.Key | undefined;
  }

  const renderPicker = (
    props: Omit<Enumeration.PickerProps, "onChange" | "draft"> = {},
    as: FC<PropsWithChildren> = wrapper,
  ): Rendered => {
    let current = props.value;
    const Harness = (): ReactElement => {
      const [value, setValue] = useState(props.value);
      return (
        <Enumeration.Picker
          {...props}
          value={value}
          onChange={(next) => {
            current = next;
            setValue(next);
          }}
          draft={() => ({ name: "Pump", entries: Enumeration.createEntries() })}
        />
      );
    };
    return Object.assign(render(<Harness />, { wrapper: as }), {
      value: () => current,
    });
  };

  /** Waits for the picker to name an enumeration other than the one it named before. */
  const created = async (
    c: Rendered,
    before?: enumeration.Key,
  ): Promise<enumeration.Enumeration> => {
    const key = await waitFor(() => {
      const next = c.value();
      if (next == null || next === before)
        throw new Error("expected a new enumeration");
      return next;
    });
    return await client.enumerations.retrieve(key);
  };

  const openPicker = async (c: Rendered, term = ""): Promise<void> => {
    fireEvent.click(await c.findByRole("button", { name: /^Enumeration/ }));
    if (term !== "")
      fireEvent.change(await c.findByPlaceholderText("Search enumerations..."), {
        target: { value: term },
      });
  };

  const createName = (term: string): string =>
    term === "" ? "New enumeration" : `Create enumeration "${term}"`;

  const openCreate = async (c: Rendered, term = ""): Promise<void> => {
    await openPicker(c, term);
    fireEvent.click(await c.findByRole("option", { name: createName(term) }));
  };

  // A listed option can render again between a find and a later click, so the click
  // finds the option as it acts.
  const pick = async (c: Rendered, e: enumeration.Enumeration): Promise<void> => {
    await openPicker(c, e.name);
    await page.getByRole("option", { name: e.name, exact: true }).click();
  };

  describe("create", () => {
    it("should not offer Create enumeration to a user who cannot create", async () => {
      const viewer = await new RoleClients(client).get("Viewer");
      const viewerWrapper = await createWrapper(viewer);
      // A render as a user who is not an admin suspends at first.
      let c: Rendered | undefined;
      await act(async () => {
        c = renderPicker({}, viewerWrapper);
      });
      if (c == null) throw new Error("expected a render");
      fireEvent.click(c.getByRole("button", { name: "Enumeration" }));
      expect(await c.findByText("No enumeration")).toBeTruthy();
      await act(async () => {});
      expect(c.queryByRole("option", { name: createName("") })).toBeNull();
    });

    it("should start a new enumeration from the draft", async () => {
      const c = renderPicker();
      await openCreate(c);
      const e = await created(c);
      expect(prompt).toHaveBeenCalledWith({ name: "Pump", entries: BLANK });
      expect(e.entries).toEqual(BLANK);
    });

    it("should name a new enumeration after the search text", async () => {
      const term = `Valve ${id.create()}`;
      const c = renderPicker();
      await openCreate(c, term);
      await created(c);
      expect(prompt).toHaveBeenCalledWith(expect.objectContaining({ name: term }));
    });

    it("should name no enumeration when the user cancels the name", async () => {
      prompt.mockResolvedValueOnce(null);
      const c = renderPicker();
      await openCreate(c);
      await act(async () => {});
      expect(prompt).toHaveBeenCalledOnce();
      expect(c.value()).toBeUndefined();
    });

    it("should list Create enumeration above No enumeration", async () => {
      const c = renderPicker();
      await openPicker(c);
      const create = await c.findByRole("option", { name: createName("") });
      const none = c.getByRole("option", { name: /No enumeration/ });
      expect(
        create.compareDocumentPosition(none) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });

    it("should not offer to create a name an enumeration has in any case", async () => {
      const e = await client.enumerations.create({
        name: `Valve ${id.create()}`,
        entries: [],
      });
      const c = renderPicker();
      const draft = `${e.name} draft`;
      await openPicker(c, draft);
      expect(await c.findByRole("option", { name: createName(draft) })).toBeTruthy();
      fireEvent.change(c.getByPlaceholderText("Search enumerations..."), {
        target: { value: e.name.toUpperCase() },
      });
      await waitFor(() =>
        expect(c.queryByRole("option", { name: /^Create enumeration/ })).toBeNull(),
      );
    });

    it("should pick an earlier enumeration after a create", async () => {
      const linked = await client.enumerations.create({
        name: `Valve ${id.create()}`,
        entries: [],
      });
      const c = renderPicker({ value: linked.key });
      await openCreate(c);
      await created(c, linked.key);
      await pick(c, linked);
      await waitFor(() => expect(c.value()).toBe(linked.key));
    });

    it("should make no copy on a second click of a typed create", async () => {
      const linked = await client.enumerations.create({
        name: id.create(),
        entries: [],
      });
      const term = `Pump ${id.create()}`;
      const c = renderPicker({ value: linked.key });
      await openCreate(c, term);
      expect(c.queryByRole("option", { name: createName(term) })).toBeNull();
      await created(c, linked.key);
      expect(prompt).toHaveBeenCalledOnce();
    });
  });

  it("should name no enumeration on No enumeration", async () => {
    const e = await client.enumerations.create({ name: id.create(), entries: [] });
    const c = renderPicker({ value: e.key });
    await openPicker(c);
    fireEvent.click(await c.findByText("No enumeration"));
    await waitFor(() => expect(c.value()).toBeUndefined());
  });

  it("should show the inherited enumeration and offer no No enumeration", async () => {
    const e = await client.enumerations.create({ name: id.create(), entries: [] });
    const c = renderPicker({ inherited: e.key });
    expect(await c.findByText(e.name)).toBeTruthy();
    await openPicker(c);
    expect(await c.findByRole("option", { name: createName("") })).toBeTruthy();
    expect(c.queryByText("No enumeration")).toBeNull();
  });

  it("should not open in preview", async () => {
    const e = await client.enumerations.create({ name: id.create(), entries: [] });
    const c = renderPicker({ value: e.key, preview: true });
    fireEvent.click(await c.findByText(e.name));
    await act(async () => {});
    expect(c.queryByText("No enumeration")).toBeNull();
  });
});
