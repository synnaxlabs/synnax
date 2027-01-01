// Copyright 2026 Synnax Labs, Inc.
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
import { color, deep, id, TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { CreatePromptStub } from "@/enumeration/testutil";
import { Button } from "@/schematic/node/general/button";
import { Primitive } from "@/schematic/node/general/button/primitive";
import { createAsyncSynnaxWrapper, createSynnaxWrapper } from "@/testutil";

const getButton = (container: HTMLElement): HTMLElement => {
  const el = container.querySelector<HTMLElement>(".lyra-btn");
  if (el == null) throw new Error("expected a button element");
  return el;
};

describe("button symbol", () => {
  it("should carry the symbol-colored + symbol-button classes and set the source color", () => {
    // The bg/border/text vars are mapped to the display/contrast vars in button.css;
    // jsdom cannot compute them, so we assert the marker classes and the source var.
    const { container } = render(<Primitive.Button fillColor="#ff0000" />);
    const btn = getButton(container);
    const cls = btn.getAttribute("class") ?? "";
    expect(cls).toContain("lyra-symbol-colored");
    expect(cls).toContain("pluto-symbol-button");
    expect(btn.style.getPropertyValue("--pluto-symbol-color")).toBe("255, 0, 0, 1");
  });

  it("should not engage the base button's concrete-color JS path", () => {
    const { container } = render(<Primitive.Button fillColor="#ff0000" />);
    const btn = getButton(container);
    // The color is not forwarded, so the base button never sets its own color var.
    expect(btn.getAttribute("class")).not.toContain("lyra-btn--custom-color");
    expect(btn.style.getPropertyValue("--pluto-btn-color")).toBe("");
  });

  it("should carry the alpha channel so a translucent button stays translucent", () => {
    const { container } = render(<Primitive.Button fillColor={[255, 0, 0, 51]} />);
    expect(getButton(container).style.getPropertyValue("--pluto-symbol-color")).toBe(
      "255, 0, 0, 0.2",
    );
  });

  it("should paint the preview with a named color from the library", async () => {
    const client = createTestClient();
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const named = await client.colors.create({
      name: `Fuel ${id.create()}`,
      light: "#00ff00",
    });
    const { container } = render(
      <Button.spec.Preview
        {...schematic.buttonNodeConfigZ.parse({
          variant: "button",
          fillColor: { type: "named", key: named.key },
        })}
      />,
      { wrapper },
    );
    await waitFor(() =>
      expect(getButton(container).style.getPropertyValue("--pluto-symbol-color")).toBe(
        "0, 255, 0, 1",
      ),
    );
  });

  it("should pass a fully transparent color through as a choice", () => {
    const { container } = render(<Primitive.Button fillColor={color.TRANSPARENT} />);
    expect(getButton(container).style.getPropertyValue("--pluto-symbol-color")).toBe(
      "0, 0, 0, 0",
    );
  });

  describe("label text", () => {
    const parseLabel = (label: Partial<schematic.LabelConfig>): schematic.LabelConfig =>
      schematic.labelConfigZ.parse(label);

    it("should keep newlines in the text", () => {
      const { container } = render(<Primitive.Button text={"LAUNCH\nPUMP VC"} />);
      expect(getButton(container).textContent).toBe("LAUNCH\nPUMP VC");
    });

    it("should align the text", () => {
      const { container } = render(
        <Primitive.Button label={parseLabel({ align: "start" })} />,
      );
      expect(getButton(container).style.textAlign).toBe("start");
    });

    it("should cap the button at a chosen wrap width", () => {
      const { container } = render(
        <Primitive.Button label={parseLabel({ maxInlineSize: 80 })} />,
      );
      expect(getButton(container).style.maxInlineSize).toBe("80px");
    });

    it("should cap the button at the default wrap width", () => {
      const { container } = render(<Primitive.Button label={parseLabel({})} />);
      expect(getButton(container).style.maxInlineSize).toBe("150px");
    });
  });

  describe("handler routing", () => {
    it("should actuate fire mode through onClick, not the raw handlers", () => {
      const onClick = vi.fn();
      const onMouseUp = vi.fn();
      const { container } = render(
        <Primitive.Button mode="fire" onClick={onClick} onMouseUp={onMouseUp} />,
      );
      const btn = getButton(container);
      fireEvent.mouseUp(btn);
      expect(onMouseUp).not.toHaveBeenCalled();
      fireEvent.click(btn);
      expect(onClick).toHaveBeenCalledTimes(1);
    });

    it("should actuate momentary mode on raw press and release", () => {
      const onClick = vi.fn();
      const onMouseDown = vi.fn();
      const onMouseUp = vi.fn();
      const { container } = render(
        <Primitive.Button
          mode="momentary"
          onClick={onClick}
          onMouseDown={onMouseDown}
          onMouseUp={onMouseUp}
        />,
      );
      const btn = getButton(container);
      fireEvent.mouseDown(btn);
      expect(onMouseDown).toHaveBeenCalledTimes(1);
      fireEvent.mouseUp(btn);
      expect(onMouseUp).toHaveBeenCalledTimes(1);
      fireEvent.click(btn);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should release a momentary press that ends outside the button", () => {
      const onMouseDown = vi.fn();
      const onMouseUp = vi.fn();
      const { container } = render(
        <Primitive.Button
          mode="momentary"
          onMouseDown={onMouseDown}
          onMouseUp={onMouseUp}
        />,
      );
      fireEvent.mouseDown(getButton(container));
      fireEvent.mouseUp(document.body);
      expect(onMouseUp).toHaveBeenCalledTimes(1);
      fireEvent.mouseUp(document.body);
      expect(onMouseUp).toHaveBeenCalledTimes(1);
    });

    it("should release a momentary press when the window loses focus", () => {
      const onMouseUp = vi.fn();
      const { container } = render(
        <Primitive.Button mode="momentary" onMouseUp={onMouseUp} />,
      );
      fireEvent.mouseDown(getButton(container));
      fireEvent.blur(window);
      expect(onMouseUp).toHaveBeenCalledTimes(1);
      fireEvent.mouseUp(document.body);
      expect(onMouseUp).toHaveBeenCalledTimes(1);
    });

    it("should release a momentary press when a native drag starts", () => {
      const onMouseUp = vi.fn();
      const { container } = render(
        <Primitive.Button mode="momentary" onMouseUp={onMouseUp} />,
      );
      fireEvent.mouseDown(getButton(container));
      fireEvent.dragStart(document.body);
      expect(onMouseUp).toHaveBeenCalledTimes(1);
      fireEvent.blur(window);
      expect(onMouseUp).toHaveBeenCalledTimes(1);
    });

    it("should send nothing from a disabled button in any mode", () => {
      for (const mode of ["fire", "momentary", "pulse"] as const) {
        const onClick = vi.fn();
        const onMouseDown = vi.fn();
        const onMouseUp = vi.fn();
        const { container, unmount } = render(
          <Primitive.Button
            mode={mode}
            disabled
            onClick={onClick}
            onMouseDown={onMouseDown}
            onMouseUp={onMouseUp}
          />,
        );
        const btn = getButton(container);
        fireEvent.mouseDown(btn);
        fireEvent.mouseUp(btn);
        fireEvent.click(btn);
        expect(
          [onClick, onMouseDown, onMouseUp].map((f) => f.mock.calls.length),
        ).toEqual([0, 0, 0]);
        unmount();
      }
    });

    it("should actuate an undelayed pulse on the raw press edge", () => {
      const onMouseDown = vi.fn();
      const { container } = render(
        <Primitive.Button mode="pulse" onMouseDown={onMouseDown} />,
      );
      fireEvent.mouseDown(getButton(container));
      expect(onMouseDown).toHaveBeenCalledTimes(1);
    });

    it("should ignore a secondary-button press in momentary mode", () => {
      const onMouseDown = vi.fn();
      const onMouseUp = vi.fn();
      const { container } = render(
        <Primitive.Button
          mode="momentary"
          onMouseDown={onMouseDown}
          onMouseUp={onMouseUp}
        />,
      );
      const btn = getButton(container);
      fireEvent.mouseDown(btn, { button: 2 });
      fireEvent.mouseUp(btn, { button: 2 });
      expect(onMouseDown).not.toHaveBeenCalled();
      expect(onMouseUp).not.toHaveBeenCalled();
    });

    it("should ignore a secondary-button press for an undelayed pulse", () => {
      const onMouseDown = vi.fn();
      const { container } = render(
        <Primitive.Button mode="pulse" onMouseDown={onMouseDown} />,
      );
      fireEvent.mouseDown(getButton(container), { button: 2 });
      expect(onMouseDown).not.toHaveBeenCalled();
    });

    describe("activation delay", () => {
      beforeEach(() => {
        vi.useFakeTimers();
      });

      afterEach(() => {
        vi.useRealTimers();
      });

      it("should swallow a fire-mode click shorter than the delay", () => {
        const onClick = vi.fn();
        const { container } = render(
          <Primitive.Button
            mode="fire"
            onClick={onClick}
            onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
          />,
        );
        const btn = getButton(container);
        fireEvent.mouseDown(btn);
        fireEvent.mouseUp(document);
        fireEvent.click(btn);
        vi.advanceTimersByTime(1000);
        expect(onClick).not.toHaveBeenCalled();
      });

      it("should fire after the delay while the button stays held", () => {
        const onClick = vi.fn();
        const { container } = render(
          <Primitive.Button
            mode="fire"
            onClick={onClick}
            onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
          />,
        );
        fireEvent.mouseDown(getButton(container));
        vi.advanceTimersByTime(499);
        expect(onClick).not.toHaveBeenCalled();
        act(() => {
          vi.advanceTimersByTime(1);
        });
        expect(onClick).toHaveBeenCalledTimes(1);
      });

      it("should gate a delayed pulse behind the hold", () => {
        const onMouseDown = vi.fn();
        const { container } = render(
          <Primitive.Button
            mode="pulse"
            onMouseDown={onMouseDown}
            onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
          />,
        );
        const btn = getButton(container);
        fireEvent.mouseDown(btn);
        expect(onMouseDown).not.toHaveBeenCalled();
        act(() => {
          vi.advanceTimersByTime(500);
        });
        expect(onMouseDown).toHaveBeenCalledTimes(1);
      });

      it("should swallow a pulse click shorter than the delay", () => {
        const onMouseDown = vi.fn();
        const { container } = render(
          <Primitive.Button
            mode="pulse"
            onMouseDown={onMouseDown}
            onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
          />,
        );
        const btn = getButton(container);
        fireEvent.mouseDown(btn);
        fireEvent.mouseUp(document);
        vi.advanceTimersByTime(1000);
        expect(onMouseDown).not.toHaveBeenCalled();
      });

      it("should ignore a secondary-button hold in fire mode", () => {
        const onClick = vi.fn();
        const { container } = render(
          <Primitive.Button
            mode="fire"
            onClick={onClick}
            onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
          />,
        );
        fireEvent.mouseDown(getButton(container), { button: 2 });
        vi.advanceTimersByTime(1000);
        expect(onClick).not.toHaveBeenCalled();
      });

      it("should ignore a secondary-button hold for a delayed pulse", () => {
        const onMouseDown = vi.fn();
        const { container } = render(
          <Primitive.Button
            mode="pulse"
            onMouseDown={onMouseDown}
            onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
          />,
        );
        fireEvent.mouseDown(getButton(container), { button: 2 });
        vi.advanceTimersByTime(1000);
        expect(onMouseDown).not.toHaveBeenCalled();
      });

      it("should ignore the delay for momentary mode", () => {
        const onMouseDown = vi.fn();
        const { container } = render(
          <Primitive.Button
            mode="momentary"
            onMouseDown={onMouseDown}
            onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
          />,
        );
        const btn = getButton(container);
        fireEvent.mouseDown(btn);
        expect(onMouseDown).toHaveBeenCalledTimes(1);
        expect(btn.style.getPropertyValue("--pluto-btn-delay")).toBe("");
      });
    });
  });
});

const CONFIG_Z = schematic.buttonNodeConfigZ;

const CONFIG = CONFIG_Z.parse({ variant: "button" });

const SynnaxWrapper = createSynnaxWrapper({ client: null });

const FormWrapper = ({ children }: PropsWithChildren): ReactElement => {
  const methods = Form.use<typeof CONFIG_Z>({
    values: deep.copy(CONFIG),
    schema: CONFIG_Z,
  });
  return (
    <SynnaxWrapper>
      <CreatePromptStub>
        <Form.Form<typeof CONFIG_Z> {...methods}>{children}</Form.Form>
      </CreatePromptStub>
    </SynnaxWrapper>
  );
};

describe("ButtonForm", () => {
  it("should show the size field with the schema default medium selected", () => {
    const { getByText } = render(
      <FormWrapper>
        <Button.spec.Form />
      </FormWrapper>,
    );
    fireEvent.click(getByText("Style"));
    expect(getByText("Size")).toBeDefined();
    expect(getByText("M").closest("button")?.getAttribute("aria-pressed")).toBe("true");
  });

  it("should not render the label size and direction fields", () => {
    const { getByText, queryByText } = render(
      <FormWrapper>
        <Button.spec.Form />
      </FormWrapper>,
    );
    fireEvent.click(getByText("Style"));
    expect(getByText("Size")).toBeDefined();
    expect(queryByText("Label size")).toBeNull();
    expect(queryByText("Label direction")).toBeNull();
  });

  it("should render the wrap width and alignment fields", () => {
    const { getByRole, getByText } = render(
      <FormWrapper>
        <Button.spec.Form />
      </FormWrapper>,
    );
    fireEvent.click(getByRole("tab", { name: "Label" }));
    expect(getByText("Wrap width")).toBeDefined();
    expect(getByText("Alignment")).toBeDefined();
  });
});
