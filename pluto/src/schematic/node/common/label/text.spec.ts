// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { Label } from "@/schematic/node/common/label";

const label = (text = "", hidden = false) => ({ text, hidden });

describe("Label.drawnText", () => {
  it("should draw the name when the label has no text", () => {
    expect(Label.drawnText(label(), "OX-PT-01")).toBe("OX-PT-01");
  });

  it("should draw its own text in place of the name", () => {
    expect(Label.drawnText(label("Chamber pressure"), "OX-PT-01")).toBe(
      "Chamber pressure",
    );
  });

  it("should draw nothing when hidden", () => {
    expect(Label.drawnText(label("Chamber pressure", true), "OX-PT-01")).toBe("");
  });
});

describe("Label.writeText", () => {
  const write = (from: ReturnType<typeof label>, text: string) => {
    const handlers = { onChange: vi.fn(), onNameChange: vi.fn() };
    Label.writeText(from, text, handlers);
    return handlers;
  };

  it("should rename the element when the label draws its name", () => {
    const { onChange, onNameChange } = write(label(), "OX-PT-02");
    expect(onNameChange).toHaveBeenCalledWith("OX-PT-02");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should change the own text of a label that has one", () => {
    const { onChange, onNameChange } = write(label("Chamber"), "Throat");
    expect(onChange).toHaveBeenCalledWith({ label: label("Throat") });
    expect(onNameChange).not.toHaveBeenCalled();
  });

  it("should go back to the name when its own text is cleared", () => {
    const { onChange } = write(label("Chamber"), "");
    expect(onChange).toHaveBeenCalledWith({ label: label() });
    expect(Label.drawnText(label(), "OX-PT-01")).toBe("OX-PT-01");
  });
});
