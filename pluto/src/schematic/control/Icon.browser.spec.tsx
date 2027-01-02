// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { withMotion } from "@synnaxlabs/lyra/styletest";
import { act, fireEvent } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Control } from "@/schematic/control";
import { TestProvider } from "@/schematic/control/testutil";
import { Lens } from "@/schematic/lens";
import { Control as BaseControl } from "@/telem/control";
import type { control } from "@/telem/control/aether";
import {
  click,
  createControl,
  type Held,
  SELF,
  type TestControl,
} from "@/telem/control/parts/testutil";
import { render, type RenderResult } from "@/testutil";

const VALVE = 1;
const PUMP = [2, 3];
const PURGE: Held = { channel: VALVE, key: "purge", name: "Purge sequence" };

interface PartProps extends Partial<Control.IconProps> {
  part: string;
  channels: number[];
  onSend?: () => void;
}

const Part = ({ part, channels, onSend, ...rest }: PartProps): ReactElement => {
  const { lost, guard } = BaseControl.Parts.usePart(part, part, channels);
  return (
    <div data-testid={part} data-lost={lost}>
      <button data-testid={`${part}-body`} onClick={guard(() => onSend?.())} />
      <Control.Icon
        part={part}
        side="bottom"
        floating
        movable={false}
        concealed={false}
        {...rest}
      />
    </div>
  );
};

describe("schematic/control/Icon", () => {
  let control: TestControl;
  beforeEach(() => {
    control = createControl();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  interface Options extends Partial<PartProps> {
    lens?: Lens.Key;
    disabled?: boolean;
    editable?: boolean;
  }

  const mount = ({
    lens = "all",
    disabled,
    editable,
    ...props
  }: Options = {}): RenderResult & {
    icon: () => HTMLElement | null;
    body: () => HTMLElement;
  } => {
    const result = render(
      <ReactFlowProvider>
        <TestProvider disabled={disabled} editable={editable}>
          <Lens.Provider lens={lens}>
            <Part part="valve" channels={[VALVE]} {...props} />
          </Lens.Provider>
        </TestProvider>
      </ReactFlowProvider>,
      { registry: control.registry, synnax: { props: null } },
    );
    return {
      ...result,
      icon: () => result.container.querySelector<HTMLElement>(".pluto-control-icon"),
      body: () => result.getByTestId("valve-body"),
    };
  };

  const labelOf = (icon: HTMLElement | null): string | null | undefined =>
    icon?.getAttribute("aria-label");

  describe("text", () => {
    it.each<[string, Held, string]>([
      ["an automation", PURGE, "Purge sequence has control. Click to take control."],
      [
        "a schematic whose user is not known",
        {
          ...PURGE,
          name: "Engine (maya)",
          source: { type: "schematic", key: "engine" },
          owner: { type: "user", key: "maya" },
        },
        "Engine (maya) has control. Click to take control.",
      ],
      [
        "this schematic",
        { ...PURGE, key: SELF },
        "You have control. Click to return control.",
      ],
      [
        "absolute control of this schematic",
        { ...PURGE, key: SELF, authority: 255 },
        "You have absolute control. Click to return control.",
      ],
      [
        "absolute control of another",
        { ...PURGE, authority: 255 },
        "Purge sequence has absolute control. It can\u2019t be taken.",
      ],
      [
        "a holder that only absolute control can take",
        { ...PURGE, authority: 254 },
        "Purge sequence has control. Only absolute control can take it.",
      ],
    ])("should name %s", async (_, held, expected) => {
      const { icon } = mount();
      await control.hold(held);
      expect(labelOf(icon())).toEqual(expected);
    });

    it("should name no action to a person who cannot take control", async () => {
      const { icon } = mount({ disabled: true });
      await control.hold(PURGE);
      expect(labelOf(icon())).toEqual("Purge sequence has control.");
      await click(icon());
      expect(control.takes).toEqual([]);
    });
  });

  describe("edit mode", () => {
    const render = async (props: Options) => {
      const r = mount({ editable: true, ...props });
      await control.hold(PURGE);
      return { ...r, edit: r.queryByRole("button", { name: "Control icon" }) };
    };

    it.each<[string, Options]>([
      ["can move it", { movable: true }],
      ["placed it", { floating: false }],
    ])(
      "should show its place and not who has control where a person %s",
      async (_, p) => {
        const { edit, icon } = await render(p);
        expect(edit).not.toBeNull();
        expect(icon()).toBeNull();
      },
    );

    it("should hide on its own spot while a person cannot move it", async () => {
      const { edit } = await render({});
      expect(edit).toBeNull();
    });

    it("should hide when a person hid it", async () => {
      const { edit } = await render({ movable: true, concealed: true });
      expect(edit).toBeNull();
    });

    it("should take no control on a click, and give the click to the symbol", async () => {
      const { edit, getByTestId } = await render({ movable: true });
      const onClick = vi.fn();
      getByTestId("valve").addEventListener("click", onClick);
      await click(edit);
      expect(control.takes).toEqual([]);
      expect(onClick).toHaveBeenCalledOnce();
    });
  });

  describe("click", () => {
    it("should take only its own channels", async () => {
      const { icon } = mount({ channels: PUMP });
      await control.hold(
        { ...PURGE, channel: PUMP[0] },
        { ...PURGE, channel: PUMP[1] },
      );
      await click(icon());
      expect(control.takes).toEqual([{ channels: PUMP, absolute: false }]);
    });

    it("should return a part of this schematic", async () => {
      const { icon } = mount();
      await control.hold({ ...PURGE, key: SELF });
      await click(icon());
      expect(control.returns).toEqual([[VALVE]]);
      expect(control.takes).toEqual([]);
    });

    it("should ignore the second click of a double click", async () => {
      const { icon } = mount();
      await control.hold(PURGE);
      await click(icon(), { detail: 1 });
      await click(icon(), { detail: 2 });
      expect(control.takes).toHaveLength(1);
    });

    it.each([255, 254])(
      "should refuse to take from another at %d",
      async (authority) => {
        const { icon } = mount();
        await control.hold({ ...PURGE, authority });
        await click(icon());
        expect(control.takes).toEqual([]);
        expect(icon()?.classList).toContain("pluto-control-icon--noticed");
      },
    );
  });

  describe("visibility", () => {
    it("should hide while nobody has control", async () => {
      const { icon } = mount();
      expect(icon()).toBeNull();
      await control.hold({ ...PURGE, authority: 0 });
      expect(icon()).toBeNull();
      await control.hold(PURGE);
      expect(icon()).not.toBeNull();
    });

    it("should keep the room of an icon that a person placed", async () => {
      const style = { translate: "4px 2px" };
      const { icon, container } = mount({ floating: false, style });
      expect(icon()).toBeNull();
      const room = container.querySelector<HTMLElement>(".pluto-control-icon__room");
      expect(room?.style.translate).toEqual(style.translate);
    });

    it("should show in the Controls lens while nobody has control", () => {
      const { icon } = mount({ lens: "controls" });
      expect(labelOf(icon())).toEqual("Nobody has control. Click to take control.");
    });

    it("should stay hidden when a person hid it", async () => {
      const { icon } = mount({ concealed: true });
      await control.hold(PURGE);
      expect(icon()).toBeNull();
    });

    it("should show a hidden icon in the Controls lens", async () => {
      const { icon } = mount({ concealed: true, lens: "controls" });
      await control.hold(PURGE);
      expect(icon()).not.toBeNull();
    });
  });

  describe("blocked command", () => {
    it("should send nothing and answer for three seconds", async () => {
      vi.useFakeTimers();
      const onSend = vi.fn();
      const { icon, body, queryByText } = mount({ onSend, concealed: true });
      await control.hold(PURGE);
      await click(body());
      expect(onSend).not.toHaveBeenCalled();
      expect(icon()?.classList).toContain("pluto-control-icon--noticed");
      const answer = "Purge sequence has control. Click this icon to take control.";
      expect(queryByText(answer)).not.toBeNull();
      await act(async () => vi.advanceTimersByTime(3000));
      expect(icon()).toBeNull();
      expect(queryByText(answer)).toBeNull();
    });

    it("should offer no action to a person who cannot take control", async () => {
      const { body, queryByText } = mount({ disabled: true });
      await control.hold(PURGE);
      await click(body());
      expect(queryByText("Purge sequence has control.")).not.toBeNull();
    });

    it("should send to a part that is free or of this schematic", async () => {
      const onSend = vi.fn();
      const { body } = mount({ onSend });
      await click(body());
      await control.hold({ ...PURGE, key: SELF });
      await click(body());
      expect(onSend).toHaveBeenCalledTimes(2);
    });
  });

  describe("loss", () => {
    it.each<control.Status>(["released", "failed"])(
      "should not count a part as taken when its writer is %s",
      async (status) => {
        const { icon } = mount();
        await control.setStatus("acquired");
        await control.hold({ ...PURGE, key: SELF });
        await control.hold(PURGE);
        expect(icon()?.classList).toContain("pluto-control-icon--lost");
        await control.setStatus(status);
        expect(icon()?.classList).not.toContain("pluto-control-icon--lost");
        expect(labelOf(icon())).toEqual(
          "Purge sequence has control. Click to take control.",
        );
        await control.setStatus("acquired");
        await control.hold({ ...PURGE, key: SELF });
        await control.setStatus(status);
        await control.hold(PURGE);
        expect(icon()?.classList).not.toContain("pluto-control-icon--lost");
      },
    );

    it("should show a part that another took until a person reads it", async () => {
      vi.useFakeTimers();
      const { icon, getByTestId } = mount();
      await control.hold({ ...PURGE, key: SELF });
      await control.hold(PURGE);
      expect(getByTestId("valve").dataset.lost).toEqual("true");
      expect(icon()?.classList).toContain("pluto-control-icon--lost");
      expect(labelOf(icon())).toEqual(
        "Purge sequence took control from you. Click to take control.",
      );
      fireEvent.pointerEnter(icon()!);
      await act(async () => vi.advanceTimersByTime(500));
      fireEvent.pointerLeave(icon()!);
      expect(getByTestId("valve").dataset.lost).toEqual("false");
      expect(icon()?.classList).not.toContain("pluto-control-icon--lost");
    });

    it("should stop the blink of the ring, and keep the ring", async () => {
      const { icon } = mount();
      await control.hold({ ...PURGE, key: SELF });
      await control.hold(PURGE);
      const { animationIterationCount, borderTopStyle } = withMotion(() => {
        const { animationIterationCount, borderTopStyle } = getComputedStyle(
          icon()!,
          "::after",
        );
        return { animationIterationCount, borderTopStyle };
      });
      expect(Number(animationIterationCount)).toBeGreaterThan(0);
      expect(borderTopStyle).toBe("solid");
    });

    it("should call without a drawing layer, which would blur the view", async () => {
      const { icon } = mount();
      await control.hold({ ...PURGE, key: SELF });
      await control.hold(PURGE);
      const animated = withMotion(() =>
        icon()!
          .getAnimations({ subtree: true })
          .filter((animation) => animation instanceof CSSAnimation)
          .map(({ effect }) =>
            effect instanceof KeyframeEffect
              ? effect.getKeyframes().flatMap((frame) => Object.keys(frame))
              : [],
          ),
      );
      expect(animated).toHaveLength(2);
      for (const keys of animated) {
        expect(keys).not.toContain("opacity");
        expect(keys).not.toContain("transform");
      }
    });

    it("should keep the loss when the pointer only passes over the icon", async () => {
      vi.useFakeTimers();
      const { icon, getByTestId } = mount();
      await control.hold({ ...PURGE, key: SELF });
      await control.hold(PURGE);
      fireEvent.pointerEnter(icon()!);
      await act(async () => vi.advanceTimersByTime(100));
      fireEvent.pointerLeave(icon()!);
      expect(getByTestId("valve").dataset.lost).toEqual("true");
    });

    it("should not count a part that the person returned", async () => {
      const { icon, getByTestId } = mount();
      await control.hold({ ...PURGE, key: SELF });
      await click(icon());
      await control.hold(PURGE);
      expect(getByTestId("valve").dataset.lost).toEqual("false");
    });
  });
});
