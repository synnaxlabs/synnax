// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { deep } from "@synnaxlabs/x";
import { act, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import {
  commitFieldInput,
  findFieldInput,
  renderInTaskForm,
} from "@/platform/task/testutil";
import {
  expectFieldStatus,
  getBySelector,
  getFieldStatus,
  getInputItem,
  getLabeledInput,
} from "@/testutil";

const { ExecutionRate, Numeric, SampleRate, StateUpdateRate, StreamRate } = Task.Fields;

const LONG = "USB-6289 may not sample 3 channels faster than 333,333 Hz";

const numberZ = z.number();

/** @returns the help text element of the field with the label. */
const helpOf = (label: string): HTMLElement =>
  getBySelector(getInputItem(label), ".lyra-input-help-text");

const boxOf = (el: Element): DOMRect => el.getBoundingClientRect();

const renderRow = async (sample: z.ZodType, stream: z.ZodType) =>
  await renderInTaskForm(
    <>
      <Flex.Box x wrap style={{ width: 600 }}>
        <SampleRate />
        <StreamRate />
      </Flex.Box>
      <div data-testid="below" />
    </>,
    {
      values: { config: { sampleRate: 25, streamRate: 5 } },
      schema: z.object({
        config: z.object({ sampleRate: sample, streamRate: stream }),
      }),
    },
  );

const below = (): number => boxOf(screen.getByTestId("below")).top;

/** Expects each word of the text to show inside its element, and no part to be cut. */
const expectWhole = (el: HTMLElement): void => {
  expect(el.scrollWidth).toBeLessThanOrEqual(el.clientWidth);
  expect(el.scrollHeight).toBeLessThanOrEqual(el.clientHeight);
  expect(boxOf(el).bottom).toBeLessThanOrEqual(below());
};

describe("fields.Rate", () => {
  it.each([
    ["Sample rate", "sampleRate", SampleRate],
    ["Stream rate", "streamRate", StreamRate],
    ["State update rate", "stateRate", StateUpdateRate],
    ["Execution rate", "executionRate", ExecutionRate],
  ])("should show the error of %s without its name", async (label, key, Field) => {
    await renderInTaskForm(<Field />, {
      values: { config: { [key]: 25 } },
      schema: z.object({ config: z.object({ [key]: numberZ.min(0).max(50) }) }),
    });
    commitFieldInput(findFieldInput(), "-3");
    await expectFieldStatus(label, "error", "Must be at least 0");
    commitFieldInput(findFieldInput(), "51");
    await expectFieldStatus(label, "error", "Must be at most 50");
  });

  it("should wrap a long message in full and give the room back", async () => {
    await renderRow(numberZ.max(100, LONG), numberZ);
    const before = below();
    commitFieldInput(getLabeledInput("Sample rate"), "101");
    await expectFieldStatus("Sample rate", "error", LONG);
    const help = helpOf("Sample rate");
    expectWhole(help);
    expect(boxOf(help).right).toBeLessThanOrEqual(
      boxOf(getInputItem("Stream rate")).left,
    );
    expect(below()).toBeGreaterThan(before);
    commitFieldInput(getLabeledInput("Sample rate"), "100");
    await waitFor(() => expect(getFieldStatus("Sample rate")).toBeUndefined());
    expect(below()).toBe(before);
  });

  it("should keep two fields with errors aligned at the top", async () => {
    await renderRow(numberZ.max(100, LONG), numberZ.min(0));
    const sample = getLabeledInput("Sample rate");
    const stream = getLabeledInput("Stream rate");
    const { top } = boxOf(sample);
    commitFieldInput(sample, "101");
    commitFieldInput(stream, "-3");
    await expectFieldStatus("Sample rate", "error", LONG);
    await expectFieldStatus("Stream rate", "error", "Must be at least 0");
    expect(boxOf(sample).top).toBe(top);
    expect(boxOf(stream).top).toBe(top);
    expect(boxOf(helpOf("Sample rate")).top).toBe(boxOf(helpOf("Stream rate")).top);
    expectWhole(helpOf("Stream rate"));
  });

  it("should show a refusal that does not name the field", async () => {
    const { form } = await renderRow(numberZ, numberZ);
    const path = deep.path<{ config: { streamRate: number } }>().config.streamRate;
    const message = "must be less than or equal to 50";
    act(() => form.current?.setStatus(path, { variant: "error", message }));
    await expectFieldStatus("Stream rate", "error", "Must be at most 50");
  });

  it("should show an error in place of the help text", async () => {
    const path = deep.path<{ config: { authority: number } }>().config.authority;
    await renderInTaskForm(
      <Numeric label="Authority" path={path} helpText="Who wins" />,
      {
        values: { config: { authority: 5 } },
        schema: z.object({ config: z.object({ authority: numberZ.max(255) }) }),
      },
    );
    expect(helpOf("Authority").textContent).toBe("Who wins");
    commitFieldInput(findFieldInput(), "256");
    await expectFieldStatus("Authority", "error", "Must be at most 255");
    commitFieldInput(findFieldInput(), "5");
    await waitFor(() => expect(helpOf("Authority").textContent).toBe("Who wins"));
  });

  it("should show a warning in full under the field", async () => {
    const { form } = await renderRow(numberZ, numberZ);
    const path = deep.path<{ config: { sampleRate: number } }>().config.sampleRate;
    act(() => form.current?.setStatus(path, { variant: "warning", message: LONG }));
    await expectFieldStatus("Sample rate", "warning", LONG);
    expectWhole(helpOf("Sample rate"));
  });
});
