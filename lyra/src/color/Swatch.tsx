// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/color/Swatch.css";

import { color, state as xstate } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { BaseSwatch, type BaseSwatchProps } from "@/color/BaseSwatch";
import { findNamed } from "@/color/named";
import { Picker, type PickerProps } from "@/color/Picker";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { useCombinedRefs } from "@/hooks";
import { Icon } from "@/icon";
import { Input } from "@/input";
import { state } from "@/state";
import { Text } from "@/text";

interface BaseProps
  extends
    Omit<BaseSwatchProps, "value" | "onChange">,
    Pick<Dialog.FrameProps, "visible" | "onVisibleChange" | "initialVisible">,
    Pick<PickerProps, "library"> {
  /**
   * If true, the swatch holds picker changes and calls `onChange` once, when the picker
   * closes. A change pending when the swatch unmounts is dropped.
   */
  onlyChangeOnBlur?: boolean;
  /**
   * If true, the swatch stands for several different colors, such as the stroke of a
   * multi-element selection. It shows stripes until the user picks a color.
   */
  mixed?: boolean;
  /**
   * If true, the swatch shows a color wheel instead of its value, as the way to a color
   * outside a set of presets.
   */
  custom?: boolean;
}

interface RequiredValueProps extends BaseProps {
  value: color.Crude;
  /** Without it, the swatch only shows the color. */
  onChange?: (value: color.Color) => void;
  fallback?: undefined;
}

interface OptionalValueProps extends BaseProps {
  value?: color.Crude;
  /** Called with undefined when the user picks Auto. */
  onChange?: (value?: color.Color) => void;
  /**
   * The color the theme paints while the value is absent. Setting it makes the value
   * optional: the picker offers an Auto button that clears it, and a swatch larger
   * than tiny marks when it shows the fallback.
   */
  fallback: color.Crude;
}

export type SwatchProps = RequiredValueProps | OptionalValueProps;

/** A change the swatch holds until the picker closes. */
interface Pending {
  value?: color.Color;
}

/** A swatch that opens the picker of its frame, which gives it the focus back. */
const Trigger = ({ ref, ...rest }: BaseSwatchProps): ReactElement => {
  const { triggerRef, visible } = Dialog.useContext();
  return (
    <BaseSwatch
      ref={useCombinedRefs(ref, triggerRef)}
      aria-haspopup="dialog"
      aria-expanded={visible}
      {...rest}
    />
  );
};

/** A color swatch that opens a picker when clicked. Takes a dropped color too. */
export const Swatch = ({
  onChange: propsOnChange,
  onVisibleChange,
  initialVisible = false,
  onlyChangeOnBlur = false,
  mixed = false,
  custom = false,
  onClick,
  value,
  fallback,
  visible: propsVisible,
  className,
  size,
  status,
  tooltip,
  hideTooltip,
  library,
  ...rest
}: SwatchProps): ReactElement => {
  // Only an OptionalValueProps caller sets a fallback, and only then does the picker
  // show the Auto button that passes undefined.
  const onChange = propsOnChange as ((value?: color.Color) => void) | undefined;
  const [visible, setVisible] = state.usePassthrough({
    initial: initialVisible,
    value: propsVisible,
    onChange: onVisibleChange,
  });
  const [pending, setPending] = useState<Pending | null>(null);
  const handleVisibleChange: xstate.Setter<boolean> = (arg) => {
    if (pending != null && !xstate.resolve(arg, visible)) {
      onChange?.(pending.value);
      setPending(null);
    }
    setVisible(arg);
  };
  const shownValue = pending != null ? pending.value : value;
  // A pending change unlinks the value when the picker closes.
  const named = pending == null ? library?.named : undefined;
  const linked =
    library == null || named == null ? undefined : findNamed(library.palettes, named);
  // Made apart from the library, so it keeps its identity when a color changes.
  const onNamedChange = library?.onNamedChange;
  const handleNamedChange = (key: string): void => {
    setPending(null);
    onNamedChange?.(key);
  };
  const shownMixed = mixed && pending == null;
  const auto = !custom && !shownMixed && shownValue == null;
  let tooltipText = "Click to change color";
  if (linked != null) tooltipText = `${linked.name}. Click to change.`;
  else if (custom) tooltipText = "Custom: pick any color";
  else if (shownMixed)
    tooltipText = "Mixed: the selection has several colors. Click to set one.";
  else if (auto) tooltipText = "Auto: the theme picks the color. Click to change.";
  const itemStatus = Input.useItemStatus(
    {
      status,
      tooltip:
        tooltip ??
        (onChange == null ? undefined : (
          <Text.Text level="small">{tooltipText}</Text.Text>
        )),
      hideTooltip,
      "aria-invalid": rest["aria-invalid"],
      "aria-describedby": rest["aria-describedby"],
    },
    true,
  );
  const Chip = onChange == null ? BaseSwatch : Trigger;
  const swatch = (
    <Chip
      disabled={onChange == null && onClick == null}
      onClick={(e) => (onChange != null ? handleVisibleChange(!visible) : onClick?.(e))}
      onChange={
        onChange == null
          ? undefined
          : (c) => {
              setPending(null);
              onChange(c);
            }
      }
      value={shownValue ?? fallback ?? color.TRANSPARENT}
      className={CSS.cls(
        CSS.BM("color-swatch", "chip"),
        auto && CSS.M("auto"),
        shownMixed && CSS.M("mixed"),
        custom && CSS.M("custom"),
        className,
      )}
      size={size}
      aria-label={custom ? "Custom color" : undefined}
      {...rest}
      status={itemStatus.status}
      aria-invalid={itemStatus["aria-invalid"]}
      aria-describedby={itemStatus["aria-describedby"]}
      tooltip={itemStatus.tooltip}
      hideTooltip={itemStatus.hideTooltip}
    >
      {auto && size !== "tiny" && <Icon.Auto />}
    </Chip>
  );
  if (onChange == null) return swatch;
  return (
    <Dialog.Frame
      visible={visible}
      onVisibleChange={handleVisibleChange}
      className={CSS.BE("color-swatch", "dropdown")}
      variant="floating"
    >
      {swatch}
      <Dialog.Dialog
        aria-label="Color picker"
        className={CSS.BE("color-swatch", "dialog")}
      >
        <Input.ItemBoundary>
          <Picker
            value={shownValue}
            fallback={fallback}
            library={
              library == null
                ? undefined
                : { ...library, named, onNamedChange: handleNamedChange }
            }
            onChange={(c) =>
              onlyChangeOnBlur ? setPending({ value: c }) : onChange(c)
            }
          />
        </Input.ItemBoundary>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
