// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { control, status } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { fireEvent, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { Control } from "@/telem/control";
import { control as controlAether } from "@/telem/control/aether";
import { render } from "@/testutil";

const makeStatus = (
  variant: status.Variant,
  details: Partial<z.infer<typeof controlAether.chipStatusDetailsZ>> = {},
): status.Status<typeof controlAether.chipStatusDetailsZ> =>
  status.create<typeof controlAether.chipStatusDetailsZ>({
    key: "test",
    name: "test",
    variant,
    message: "",
    details: { authority: undefined, valid: false, ...details },
  });

describe("tooltipMessage", () => {
  it("should return controlled style when the user has control", () => {
    const result = Control.tooltipMessage(makeStatus("success"));
    expect(result).toEqual({
      message: "You're in control. Release the schematic to give up control.",
      chipColor: "var(--pluto-primary-z)",
      chipIcon: Icon.Circle,
    });
  });

  it("should return absolute control style with background", () => {
    const result = Control.tooltipMessage(
      makeStatus("success", { authority: control.ABSOLUTE_AUTHORITY }),
    );
    expect(result).toEqual({
      message: "You have absolute control. Click to release.",
      chipColor: "var(--pluto-secondary-z)",
      chipIcon: Icon.Circle,
      buttonStyle: { background: "var(--pluto-secondary-z-30)" },
    });
  });

  it("should return error style with square icon when someone else has control", () => {
    const result = Control.tooltipMessage(makeStatus("error"));
    expect(result).toEqual({
      message: "Not controlled by you. Click to take absolute control.",
      chipColor: "var(--pluto-error-z)",
      chipIcon: Icon.Square,
    });
  });

  it("should return uncontrolled style when the channel is uncontrolled", () => {
    const result = Control.tooltipMessage(makeStatus("disabled", { valid: true }));
    expect(result).toEqual({
      message: "Uncontrolled. Click to take control.",
      chipColor: "var(--pluto-gray-l11)",
      chipIcon: Icon.Circle,
    });
  });

  it("should return disabled style when no channel is connected", () => {
    const result = Control.tooltipMessage(makeStatus("disabled", { valid: false }));
    expect(result).toEqual({
      message: "No channel connected",
      chipColor: "var(--pluto-text-disabled)",
      chipIcon: Icon.Circle,
      disabled: true,
    });
  });

  it("should return error style for an unexpected variant", () => {
    const result = Control.tooltipMessage(makeStatus("info"));
    expect(result).toEqual({
      message: "Unexpected status",
      chipColor: "var(--pluto-error-z)",
      chipIcon: Icon.Square,
    });
  });
});

describe("Chip", () => {
  it("should set the sink on each click while the status stays the same", async () => {
    const source = telemTest.source(makeStatus("success", { authority: 200 }));
    const sink = telemTest.sink<boolean>();
    const sourceSpec: telem.StatusSourceSpec = {
      type: telemTest.TestSource.TYPE,
      props: { testId: source.id },
      variant: "source",
      valueType: "status",
    };
    const { getByRole } = render(
      <Control.Chip source={sourceSpec} sink={telemTest.booleanSinkSpec(sink)} />,
      { registry: controlAether.REGISTRY },
    );
    const button = getByRole("button");
    await waitFor(() => expect(button.hasAttribute("disabled")).toBe(false));
    fireEvent.click(button);
    fireEvent.click(button);
    await waitFor(() => expect(sink.values).toEqual([true, true]));
  });
});
