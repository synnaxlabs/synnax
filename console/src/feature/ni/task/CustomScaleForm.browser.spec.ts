// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(
  (): { engine: "web" | "tauri"; files: Map<string, string> } => ({
    engine: "tauri",
    files: new Map(),
  }),
);

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

vi.mock("@tauri-apps/api/path", () => ({ sep: vi.fn(() => "/") }));
vi.mock("@tauri-apps/plugin-dialog", () => ({ open: vi.fn() }));
// The Tauri fs plugin is an IPC seam with no backend in a spec, so it reads the files
// that a spec picks.
vi.mock("@tauri-apps/plugin-fs", () => ({
  readDir: vi.fn(),
  readFile: vi.fn(async (path: string) => {
    const contents = mocks.files.get(path);
    if (contents == null) throw new Error(`no file at ${path}`);
    return new TextEncoder().encode(contents);
  }),
  readTextFile: vi.fn(),
}));

import type { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { open } from "@tauri-apps/plugin-dialog";

import { NI } from "@/feature/ni";
import { renderNITaskForm } from "@/feature/ni/task/testutil";
import {
  commitFieldInput,
  preloadForms,
  selectFromDropdown,
} from "@/platform/task/testutil";
import {
  fakePickedFile,
  findDialogTriggerByText,
  getIconButton,
  getInputTable,
  interceptFilePicker,
} from "@/testutil";

const openMock = vi.mocked(open);

const client = createTestClient();

await preloadForms(NI.Task.FORMS);

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<NI.Task.AnalogWriteSchemas> = {
  name: "NI analog write task",
  type: NI.Task.ANALOG_WRITE_TYPE,
  config: NI.Task.ANALOG_WRITE_SCHEMAS.config.parse({}),
};

/** Puts a CSV file at the path that the next file dialog picks. */
const pickCSV = (name: string, contents: string): void => {
  const path = `/scale-spec/${name}`;
  mocks.files.set(path, contents);
  openMock.mockResolvedValue(path);
};

beforeEach(() => {
  mocks.engine = "tauri";
});

type VoltageChannel = Extract<NI.Task.AOChannel, { type: "ao_voltage" }>;

const createChannel = (customScale: NI.Task.Scale): VoltageChannel => ({
  ...(NI.Task.createAOChannel("ao_voltage") as VoltageChannel),
  key: id.create(),
  port: 0,
  customScale,
});

const renderWithScale = async (customScale: NI.Task.Scale) => {
  const config: task.Payload<NI.Task.AnalogWriteSchemas>["config"] = {
    ...NI.Task.ANALOG_WRITE_SCHEMAS.config.parse({}),
    channels: [createChannel(customScale)],
  };
  const draft = await client.tasks.create(
    { ...ZERO_DRAFT, config },
    NI.Task.ANALOG_WRITE_SCHEMAS,
    { renameIfTaken: true },
  );
  const result = await renderNITaskForm(NI.Task.FORMS[NI.Task.ANALOG_WRITE_TYPE], {
    client,
    taskKey: draft.key,
  });
  return { ...result, draft };
};

describe("CustomScaleForm", () => {
  it("should swap the scale fields when a different scale type is selected", async () => {
    await renderWithScale(NI.Task.createScale("none"));
    await screen.findByText("Custom scaling");
    expect(screen.queryByText("Slope")).toBeNull();
    await selectFromDropdown("None", "Linear");
    await waitFor(() => expect(screen.getByText("Slope")).toBeTruthy());
    expect(screen.getByText("Y-intercept")).toBeTruthy();
    await selectFromDropdown("Linear", "Map");
    await waitFor(() => expect(screen.getByText("Pre-scaled min")).toBeTruthy());
    expect(screen.queryByText("Slope")).toBeNull();
    await selectFromDropdown("Map", "Polynomial");
    await waitFor(() =>
      expect(screen.getAllByText("Forward coefficients").length).toBeGreaterThan(0),
    );
  });

  it("should store coefficients added and removed in the polynomial editor", async () => {
    const { draft } = await renderWithScale({
      ...(NI.Task.createScale("polynomial") as Extract<
        NI.Task.Scale,
        { type: "polynomial" }
      >),
      forwardCoeffs: [1, 2, 3],
    });
    await screen.findByText("Forward coefficients");
    const forward = getInputTable("Forward coefficients");
    expect(forward.rows).toHaveLength(3);
    fireEvent.click(getIconButton(forward.rows[1], "close"));
    await waitFor(() =>
      expect(getInputTable("Forward coefficients").rows).toHaveLength(2),
    );
    fireEvent.click(getInputTable("Reverse coefficients").add);
    await waitFor(() =>
      expect(getInputTable("Reverse coefficients").rows).toHaveLength(1),
    );
    commitFieldInput(getInputTable("Reverse coefficients").cell(0), "7.5");
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
      });
      const [channel] = config.channels;
      assert(channel.type === "ao_voltage");
      assert(channel.customScale.type === "polynomial");
      // The middle coefficient goes, not the last one.
      expect(channel.customScale.forwardCoeffs).toEqual([1, 3]);
      expect(channel.customScale.reverseCoeffs).toEqual([7.5]);
    });
  });

  it("should populate the column selects from a loaded table CSV", async () => {
    pickCSV("table.csv", "raw_col,scaled_col\n1,10\n2,20\n3,30\n");
    await renderWithScale(NI.Task.createScale("table"));
    await screen.findByText("Table CSV");
    fireEvent.click(screen.getByText("Select file"));
    await findDialogTriggerByText("raw_col");
    await findDialogTriggerByText("scaled_col");
    expect(screen.getByText(/table\.csv/)).toBeTruthy();
  });

  it("should let the scaled column be reassigned after a load", async () => {
    pickCSV("table2.csv", "col_a,col_b,col_c\n1,10,100\n2,20,200\n");
    await renderWithScale(NI.Task.createScale("table"));
    await screen.findByText("Table CSV");
    fireEvent.click(screen.getByText("Select file"));
    await findDialogTriggerByText("col_b");
    await selectFromDropdown("col_b", "col_c");
    await findDialogTriggerByText("col_c");
  });

  it("should load a table CSV in the browser runtime", async () => {
    mocks.engine = "web";
    openMock.mockClear();
    const picker = interceptFilePicker();
    await renderWithScale(NI.Task.createScale("table"));
    await screen.findByText("Table CSV");
    fireEvent.click(screen.getByText("Select file"));
    await waitFor(() => expect(picker.lastInput()).toBeDefined());
    picker.selectFiles([
      fakePickedFile("browser.csv", "web_raw,web_scaled\n1,10\n2,20\n"),
    ]);
    await findDialogTriggerByText("web_raw");
    await findDialogTriggerByText("web_scaled");
    expect(screen.getByText(/browser\.csv/)).toBeTruthy();
    expect(openMock).not.toHaveBeenCalled();
  });

  describe("manual entry", () => {
    it("should append rows with an increasing pre-scaled value", async () => {
      await renderWithScale(NI.Task.createScale("table"));
      await screen.findByText("Values");
      expect(getInputTable("Values").rows).toHaveLength(0);
      fireEvent.click(getInputTable("Values").add);
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(1));
      fireEvent.click(getInputTable("Values").add);
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(2));
      const table = getInputTable("Values");
      expect(table.cell(0, 0).value).toBe("0");
      expect(table.cell(1, 0).value).toBe("1");
    });

    it("should keep an edited pair in the table", async () => {
      await renderWithScale({
        ...(NI.Task.createScale("table") as Extract<NI.Task.Scale, { type: "table" }>),
        preScaledVals: [1, 2],
        scaledVals: [10, 20],
      });
      await screen.findByText("Values");
      commitFieldInput(getInputTable("Values").cell(1, 1), "25");
      await waitFor(() => expect(getInputTable("Values").cell(1, 1).value).toBe("25"));
      expect(getInputTable("Values").cell(0, 1).value).toBe("10");
    });

    it("should remove the row whose button is clicked", async () => {
      await renderWithScale({
        ...(NI.Task.createScale("table") as Extract<NI.Task.Scale, { type: "table" }>),
        preScaledVals: [1, 2, 3],
        scaledVals: [10, 20, 30],
      });
      await screen.findByText("Values");
      fireEvent.click(getIconButton(getInputTable("Values").rows[1], "close"));
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(2));
      const table = getInputTable("Values");
      expect(table.cell(0, 0).value).toBe("1");
      expect(table.cell(1, 0).value).toBe("3");
    });

    it("should fill the table from a pasted block", async () => {
      await renderWithScale(NI.Task.createScale("table"));
      await screen.findByText("Values");
      fireEvent.click(getInputTable("Values").add);
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(1));
      const cell = getInputTable("Values").cell(0, 0);
      fireEvent.focus(cell);
      const clipboardData = new DataTransfer();
      clipboardData.setData("text/plain", "1\t10\n2\t20\n3\t30");
      // fireEvent.paste copies only own properties onto a new DataTransfer, which
      // drops the data set above.
      fireEvent(cell, new ClipboardEvent("paste", { clipboardData, bubbles: true }));
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(3));
      const table = getInputTable("Values");
      expect(table.cell(2, 0).value).toBe("3");
      expect(table.cell(2, 1).value).toBe("30");
    });

    it("should reject a CSV with an empty cell", async () => {
      pickCSV("ragged.csv", "raw_col,scaled_col\n1,10\n2,\n3,30\n");
      await renderWithScale(NI.Task.createScale("table"));
      await screen.findByText("Table CSV");
      fireEvent.click(screen.getByText("Select file"));
      await screen.findByText("Column scaled_col has an empty cell");
      expect(getInputTable("Values").rows).toHaveLength(0);
    });

    it("should load the chosen columns of a CSV whose other column is longer", async () => {
      pickCSV("notes.csv", "raw_col,scaled_col,notes\n1,10,a\n2,20,b\n,,c\n");
      await renderWithScale(NI.Task.createScale("table"));
      await screen.findByText("Table CSV");
      fireEvent.click(screen.getByText("Select file"));
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(2));
      expect(getInputTable("Values").cell(1, 1).value).toBe("20");
    });

    it("should reject a CSV whose chosen column ends early", async () => {
      pickCSV("short.csv", "raw_col,scaled_col\n1,10\n2,20\n3,\n");
      await renderWithScale(NI.Task.createScale("table"));
      await screen.findByText("Table CSV");
      fireEvent.click(screen.getByText("Select file"));
      await screen.findByText(
        "Pre-scaled 3 values and scaled 2 values must be the same length",
      );
      expect(getInputTable("Values").rows).toHaveLength(0);
    });

    it("should load a CSV with quoted fields", async () => {
      pickCSV("quoted.csv", '"raw_col","scaled_col"\n"1","10"\n"2","20"\n');
      await renderWithScale(NI.Task.createScale("table"));
      await screen.findByText("Table CSV");
      fireEvent.click(screen.getByText("Select file"));
      await findDialogTriggerByText("raw_col");
      await findDialogTriggerByText("scaled_col");
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(2));
      const table = getInputTable("Values");
      expect(table.cell(1, 0).value).toBe("2");
      expect(table.cell(1, 1).value).toBe("20");
    });

    it("should flag a stored scale whose columns are unpaired", async () => {
      await renderWithScale({
        ...(NI.Task.createScale("table") as Extract<NI.Task.Scale, { type: "table" }>),
        preScaledVals: [1, 2, 3],
        scaledVals: [10, 20],
      });
      await screen.findByText(
        "Pre-scaled 3 values and scaled 2 values must be the same length",
      );
      expect(getInputTable("Values").rows).toHaveLength(3);
    });

    it("should show the values loaded from a CSV", async () => {
      pickCSV("table3.csv", "raw_col,scaled_col\n1,10\n2,20\n3,30\n");
      await renderWithScale(NI.Task.createScale("table"));
      await screen.findByText("Table CSV");
      fireEvent.click(screen.getByText("Select file"));
      await waitFor(() => expect(getInputTable("Values").rows).toHaveLength(3));
      const table = getInputTable("Values");
      expect(table.cell(0, 0).value).toBe("1");
      expect(table.cell(2, 1).value).toBe("30");
    });
  });
});
