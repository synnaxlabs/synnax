// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/Input.css";

import {
  type ReactElement,
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { Button } from "@/button";
import { Component } from "@/component";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Flex } from "@/flex";
import { Generic } from "@/generic";
import { useCombinedRefs, useResize } from "@/hooks";
import { ItemBoundary, useItemStatus, useLabelledBy } from "@/input/Item";
import type { InputProps, Variant } from "@/input/types";
import type { Status } from "@/status";
import { Text as BaseText } from "@/text";
import type { Tooltip } from "@/tooltip";

const NATIVE_PREVIEW_TYPES = new Set(["date", "time", "datetime-local", "password"]);

export interface TextProps
  extends
    InputProps<string>,
    Omit<Button.ExtensionProps, "variant">,
    Tooltip.ExtensionProps {
  selectOnFocus?: boolean;
  centerPlaceholder?: boolean;
  resetOnBlurIfEmpty?: boolean;
  status?: Status.Variant;
  variant?: Variant;
  placeholder?: ReactNode;
  children?: ReactNode;
  endContent?: ReactNode;
  startContent?: ReactNode;
  onlyChangeOnBlur?: boolean;
  area?: boolean;
  flush?: boolean;
}

/**
 * A controlled string input component.
 *
 * @param props - The props for the input component. Unlisted props are passed to the
 * underlying input element.
 * @param props.value - The value of the input.
 * @param props.onChange - A function to call when the input value changes.
 * @param props.size - The size of the input: "small" | "medium" | "large".
 * @param props.selectOnFocus - Whether the input should select its contents when
 * focused. With `autoFocus`, the input selects them when it mounts.
 * @param props.centerPlaceholder - Whether the placeholder should be centered.
 * @param props.resetOnBlurIfEmpty - Whether the input should reset to its previous
 * value if blurred while it is empty or holds only spaces.
 * @param props.onlyChangeOnBlur - If true, the input calls `onChange` only when the
 * user blurs it or presses 'Enter', and only when the text differs from `value`. In an
 * area, 'Enter' adds a line, and Mod+Enter commits. Esc discards the typed text.
 * @param props.flush - Marks the input as its surface's sole keystroke target,
 * removing the focus ring and widening the content inset.
 * @param props.onKeyDown - Called before the input handles Escape, which blurs the
 * input and stops there unless `onKeyDown` prevents the default. In a modal, Escape
 * goes on to close the modal.
 */
export const Text = ({
  size = "medium",
  ref,
  value,
  onChange,
  className,
  onFocus,
  onKeyDown,
  onPaste,
  selectOnFocus = false,
  centerPlaceholder = false,
  placeholder,
  variant = "outlined",
  level,
  onBlur,
  disabled,
  resetOnBlurIfEmpty = false,
  status,
  weight,
  style,
  color: pColor,
  sharp,
  onlyChangeOnBlur = false,
  endContent,
  full,
  children,
  grow,
  shrink,
  borderColor,
  borderWidth,
  bordered,
  rounded,
  tabIndex,
  command,
  shortcut,
  textColor,
  textVariant,
  preventClick,
  onClickDelay,
  startContent,
  tooltip,
  tooltipLocation,
  hideTooltip,
  reveal,
  area,
  flush = false,
  preview,
  propagateClick,
  autoFocus,
  ...rest
}: TextProps): ReactElement => {
  const cachedFocusRef = useRef(value);
  const [tempValue, setTempValue] = useState<string | null>(null);
  // Set by an Esc, so no blur commits until the next edit.
  const discardedRef = useRef(false);
  const internalRef = useRef<HTMLInputElement>(null);
  // True from when the window leaves with the focus in the input until the next press
  // or key, since the focus comes back with the window.
  const windowLeftRef = useRef(false);
  // Whether the release of the press under way selects the text.
  const pressSelectsRef = useRef(false);
  // A focus with no pointer has no mouse up to select the text.
  useEffect(() => {
    if (!autoFocus || !selectOnFocus) return;
    internalRef.current?.select();
  }, []);

  const handleBlur = (e: React.FocusEvent<HTMLInputElement>): void => {
    windowLeftRef.current = document.activeElement === e.currentTarget;
    let committed: string | null = null;
    // Only the user's edit commits, so a change from elsewhere while focused stays.
    if (resetOnBlurIfEmpty && e.target.value.trim() === "")
      committed = onlyChangeOnBlur ? null : cachedFocusRef.current;
    else if (
      onlyChangeOnBlur &&
      !discardedRef.current &&
      tempValue !== cachedFocusRef.current
    )
      committed = tempValue;
    if (committed != null && committed !== value) onChange?.(committed);
    discardedRef.current = false;
    setTempValue(null);
    onBlur?.(e);
  };

  const handleChange = (e: React.ChangeEvent<HTMLInputElement>): void => {
    if (disabled) return;
    if (!onlyChangeOnBlur) {
      onChange?.(e.target.value);
      return;
    }
    discardedRef.current = false;
    setTempValue(e.target.value);
  };

  const handleFocus = (e: React.FocusEvent<HTMLInputElement>): void => {
    if (onlyChangeOnBlur) setTempValue(value);
    onFocus?.(e);
    cachedFocusRef.current = e.target.value;
  };

  // A table that takes a block paste writes this cell in place of the typed text.
  const handlePaste = (e: React.ClipboardEvent<HTMLInputElement>): void => {
    onPaste?.(e);
    if (onlyChangeOnBlur && e.defaultPrevented) setTempValue(null);
  };

  // Start and end content ignore the pointer, and a textarea leaves slack around
  // itself, so a press on the frame focuses the input. Preventing the default keeps
  // the press from first moving focus to the body. A button in a slot, or in a dialog
  // that it opens, keeps its own press.
  const handleFrameMouseDown = (e: React.MouseEvent<HTMLDivElement>): void => {
    const input = internalRef.current;
    if (disabled || input == null) return;
    const selects =
      selectOnFocus && (document.activeElement !== input || windowLeftRef.current);
    windowLeftRef.current = false;
    pressSelectsRef.current = selects && e.target === input;
    if (e.target === input) return;
    if (!(e.target instanceof Element)) return;
    if (e.target.closest(`.${CSS.B("btn")}`) !== e.currentTarget) return;
    e.preventDefault();
    input.focus();
    if (selects) input.select();
  };

  const handleMouseUp = (e: React.MouseEvent<HTMLInputElement>): void => {
    // This looks hacky, but it's the only way to consistently select the text
    // after the focus event. Chromium keeps the selection of a blurred input. By
    // default, the release of a press on selected text clears it.
    if (!pressSelectsRef.current) return;
    pressSelectsRef.current = false;
    e.currentTarget.select();
    e.preventDefault();
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>): void => {
    windowLeftRef.current = false;
    const commits = e.key === "Enter" && (!area || e.metaKey || e.ctrlKey);
    if (onlyChangeOnBlur && commits) e.currentTarget.blur();
    onKeyDown?.(e);
    if (e.key !== "Escape") return;
    if (onlyChangeOnBlur) {
      discardedRef.current = true;
      setTempValue(value);
    }
    if (e.defaultPrevented) return;
    e.currentTarget.blur();
    // Escape in a field of a modal also closes the modal. Anywhere else the field takes
    // it, so a modal around the field's dropdown stays open.
    if (Dialog.inModal(e.currentTarget)) return;
    e.stopPropagation();
    e.preventDefault();
  };

  // An input's text is no scroll container a CSS scroll timeline can watch, so the
  // input measures itself to fade a cut value. It marks the element without a render:
  // a render in a ResizeObserver callback flushes pending updates in the observer loop.
  const measureCut = (el: HTMLElement | null): void => {
    if (el != null && !area)
      el.classList.toggle(CSS.M("cut"), el.scrollWidth > el.clientWidth);
  };
  // The mark waits for the next frame. In WebKit its restyle can lay out the scrollbars
  // of an ancestor again, and a resize inside this callback loops the observer.
  const cutFrame = useRef(0);
  const resizeRef = useResize<HTMLInputElement>(
    (_, el) => {
      cutFrame.current = requestAnimationFrame(() => measureCut(el));
    },
    { deferred: true },
  );
  useLayoutEffect(() => () => cancelAnimationFrame(cutFrame.current), []);
  useLayoutEffect(
    () => measureCut(internalRef.current),
    [value, tempValue, measureCut],
  );

  const combinedRef = useCombinedRefs(ref, internalRef, resizeRef);

  const inputStyle = { fontWeight: weight };

  const ariaLabelledBy = useLabelledBy(rest);
  const itemStatus = useItemStatus(
    {
      status,
      tooltip,
      hideTooltip,
      "aria-invalid": rest["aria-invalid"],
      "aria-describedby": rest["aria-describedby"],
    },
    variant === "outlined" && preview !== true,
  );

  const showPlaceholder =
    preview !== true &&
    (value == null || value.length === 0) &&
    tempValue == null &&
    placeholder != null &&
    typeof placeholder !== "string";

  if (tabIndex == null && preview) tabIndex = -1;

  // A native date input formats its value for display, and a password input hides it,
  // so a preview keeps the element. Every other type renders static text: an input
  // cannot shrink to its content, which strands end content far from the value.
  const staticPreview =
    preview === true &&
    !NATIVE_PREVIEW_TYPES.has((rest as { type?: string }).type ?? "");

  const outerProps: Flex.BoxProps = {
    style,
    full,
    grow,
    shrink,
  };
  const hasChildren = children != null;
  const restButtonProps = hasChildren ? {} : outerProps;

  const baseInput = (
    <Button.Button
      el="div"
      x
      empty
      align="center"
      className={CSS.cls(
        CSS.B("input"),
        CSS.M("focus-frozen"),
        flush && CSS.M("flush"),
        CSS.disabled(disabled),
        itemStatus.status != null && CSS.M(itemStatus.status),
        className,
      )}
      size={size}
      level={level}
      color={pColor}
      sharp={sharp}
      status={itemStatus.status}
      bordered={bordered}
      borderColor={borderColor}
      borderWidth={borderWidth}
      pack
      variant={variant}
      preview={preview}
      rounded={rounded}
      tabIndex={tabIndex}
      command={command}
      shortcut={shortcut}
      textColor={textColor}
      textVariant={textVariant}
      preventClick={preventClick}
      onClickDelay={onClickDelay}
      tooltip={itemStatus.tooltip}
      tooltipLocation={tooltipLocation}
      hideTooltip={itemStatus.hideTooltip}
      reveal={reveal}
      propagateClick={propagateClick}
      onMouseDown={handleFrameMouseDown}
      {...restButtonProps}
    >
      {showPlaceholder && (
        <BaseText.Text
          className={CSS.cls(
            CSS.visible(false),
            CSS.BE("input", "placeholder"),
            centerPlaceholder && CSS.M("centered"),
          )}
          level={level ?? Component.SIZE_TEXT_LEVELS[size]}
          overflow="fade"
        >
          {placeholder}
        </BaseText.Text>
      )}
      {startContent != null && (
        <BaseText.Text
          el="div"
          className={CSS.BE("input", "start-content")}
          level={level ?? Component.SIZE_TEXT_LEVELS[size]}
        >
          {startContent}
        </BaseText.Text>
      )}
      {staticPreview ? (
        <BaseText.Text
          className={CSS.BE("input", "preview-value")}
          level={level ?? Component.SIZE_TEXT_LEVELS[size]}
          overflow={area ? undefined : "nowrap"}
        >
          {value}
        </BaseText.Text>
      ) : (
        <Generic.Element<"textarea" | "input">
          el={area ? "textarea" : "input"}
          ref={combinedRef}
          value={tempValue ?? value ?? ""}
          role="textbox"
          onChange={handleChange}
          autoCapitalize="off"
          autoComplete="off"
          autoCorrect="off"
          onFocus={handleFocus}
          onKeyDown={handleKeyDown}
          tabIndex={tabIndex}
          onMouseUp={handleMouseUp}
          onBlur={handleBlur}
          onPaste={handlePaste}
          autoFocus={autoFocus}
          disabled={disabled}
          placeholder={typeof placeholder === "string" ? placeholder : undefined}
          style={inputStyle}
          {...rest}
          aria-invalid={itemStatus["aria-invalid"]}
          aria-describedby={itemStatus["aria-describedby"]}
          aria-labelledby={ariaLabelledBy}
        />
      )}
      {endContent != null && (
        <BaseText.Text
          el="div"
          className={CSS.BE("input", "end-content")}
          level={level ?? Component.SIZE_TEXT_LEVELS[size]}
        >
          {endContent}
        </BaseText.Text>
      )}
    </Button.Button>
  );
  if (children == null) return baseInput;
  return (
    <Flex.Box x pack className={CSS.BE("input", "container")} {...outerProps}>
      {baseInput}
      <ItemBoundary>{children}</ItemBoundary>
    </Flex.Box>
  );
};
