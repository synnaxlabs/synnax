// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/button/Button.css";

import { color, record, text, TimeSpan } from "@synnaxlabs/x";
import {
  type KeyboardEvent as ReactKeyboardEvent,
  type KeyboardEventHandler,
  type MouseEvent as ReactMouseEvent,
  type ReactElement,
  useRef,
} from "react";

import { Component } from "@/component";
import { CSS } from "@/css";
import type { Generic } from "@/generic";
import { useCombinedRefs, useHold, type UseHoldProps } from "@/hooks";
import { Icon } from "@/icon";
import { Text } from "@/text";
import { Shortcut } from "@/shortcut";
import { Theming } from "@/theming";
import { Tooltip } from "@/tooltip";
import { Triggers } from "@/triggers";
import { ownsEvent } from "@/util";

/** The elements a Button can render as. `a` makes it a link, `label` a form control. */
export type ElementType = "button" | "a" | "div" | "label" | "textarea";

/**
 * The rest-state emphasis of the button chassis. A glyph button never fills, so its
 * icon alone shows hover and press. Use it for an action inside another control, such
 * as a tab's close button. A shadow button draws no box at rest, for a field that reads
 * as its value, and draws the outlined box on hover, on press, and while it is open.
 */
export type Variant = "filled" | "outlined" | "text" | "glyph" | "card" | "shadow";

/** The button-specific props {@link ButtonProps} adds to its element's own props. */
export interface ExtensionProps
  extends Omit<Text.ExtensionProps, "variant">, Tooltip.ExtensionProps {
  /** The rest-state emphasis. Defaults to "outlined". */
  variant?: Variant;
  /**
   * A command whose keys click the button while it is mounted and enabled, in the
   * enclosing {@link Shortcut.Area}.
   */
  command?: string;
  /**
   * Shows a command's keys beside the label. true shows the keys of `command`; a
   * command name shows that command's keys, for a button whose key runs elsewhere.
   */
  shortcut?: boolean | string;
  /** @deprecated Use `command`. A keyboard trigger that clicks the button. */
  trigger?: Triggers.Trigger;
  /** @deprecated Use `shortcut`. Renders the keys of `trigger`, or of its own. */
  triggerIndicator?: boolean | Triggers.Trigger;
  /** Overrides the label color without moving the chassis off its variant. */
  textColor?: Text.TextProps["color"];
  /** The text variant of the label. */
  textVariant?: Text.Variant;
  /** Blocks interaction and dims the button. */
  disabled?: boolean;
  /** Renders the button flat and inert, for a preview of an interface. */
  preview?: boolean;
  /** Swallows the click without calling onClick. Use for a button that is momentarily
   * inapplicable but must not read as disabled. */
  preventClick?: boolean;
  /**
   * Lets the click reach an ancestor's handler. Clicks stop at the button otherwise.
   */
  propagateClick?: boolean;
  /** Holds onClick until the button has been held this long, filling a progress bar
   * meanwhile. Use it to guard a destructive action. */
  onClickDelay?: number | TimeSpan;
  /** Marks the button as a hidden action its lyra--reveals container shows. */
  reveal?: boolean;
}

/** The props for the {@link Button} component. */
export type ButtonProps<E extends ElementType = "button"> = Omit<
  Generic.OptionalElementProps<E>,
  "color" | "onClick" | "onMouseDown" | "onKeyDown" | "onKeyUp"
> &
  ExtensionProps &
  Pick<UseHoldProps<HTMLElement>, "onClick" | "onMouseDown"> & {
    onKeyDown?: KeyboardEventHandler<HTMLElement>;
    onKeyUp?: KeyboardEventHandler<HTMLElement>;
  };

const MODULE_CLASS = "btn";
const COLOR_VARIABLE = CSS.variable("btn-color");
const TEXT_COLOR_VARIABLE = CSS.variable("btn-text-color");
const DELAY_VARIABLE = CSS.variable("btn-delay");

const resolveTriggerIndicator = (
  triggerIndicator: boolean | Triggers.Trigger | undefined,
  trigger: Triggers.Trigger | undefined,
): Triggers.Trigger | undefined => {
  if (triggerIndicator === true) return trigger;
  if (triggerIndicator != null && triggerIndicator !== false) return triggerIndicator;
  return undefined;
};

const resolveShortcut = (
  shortcut: boolean | string | undefined,
  command: string | undefined,
): string | undefined => {
  if (shortcut === true) return command;
  if (typeof shortcut === "string") return shortcut;
  return undefined;
};

interface CommandProps {
  command: string;
  onRun: () => void;
}

// Provides the command only while it is mounted, so a disabled button gives up its key.
const Command = ({ command, onRun }: CommandProps): null => {
  Shortcut.useCommand(command, onRun);
  return null;
};

/**
 * The standard clickable. Renders as a `button` unless `el` names another
 * {@link ElementType}, carries an optional command and tooltip, and lays its
 * icons and label out on the shared size scale.
 *
 * @example <Button.Button onClick={save}><Icon.Save />Save</Button.Button>
 * @example <Button.Button variant="text" command="save" shortcut>Save</Button.Button>
 */
export const Button = <E extends ElementType = "button">(
  props: ButtonProps<E>,
): ReactElement => {
  const {
    size: sizeProp,
    variant = "outlined",
    className,
    disabled,
    preview,
    preventClick: preventClickProp,
    level: levelProp,
    command,
    shortcut,
    trigger,
    triggerIndicator,
    onClickDelay = 0,
    onClick,
    onKeyDown,
    onKeyUp,
    color: colorVal,
    status,
    style,
    onMouseDown,
    textColor,
    textVariant,
    tabIndex: tabIndexProp,
    children,
    defaultEl = "button",
    el,
    reveal,
    propagateClick = false,
    draggable,
    href,
    ref,
    tooltip,
    tooltipLocation,
    hideTooltip,
    ...rest
  }: ButtonProps<ElementType> = props;
  const elRef = useRef<HTMLElement>(null);
  const combinedRef = useCombinedRefs<HTMLElement>(ref, elRef);
  const isDisabled = disabled === true || status === "loading" || status === "disabled";
  const preventClick = preventClickProp === true || preview === true;
  const hold = useHold({
    onClick,
    onMouseDown,
    onClickDelay: TimeSpan.fromMilliseconds(onClickDelay),
    disabled: isDisabled || preview === true,
  });

  const tabIndex =
    disabled || (preventClick && tabIndexProp == null) ? -1 : tabIndexProp;

  const handleClick = (e: ReactMouseEvent<HTMLElement>) => {
    if (!propagateClick) e.stopPropagation();
    if (isDisabled || preview === true || preventClick) return;
    hold.onClick(e);
  };

  // A non-button chassis has no native Enter/Space activation, so a focusable one gets
  // it from the component. tabIndex -1 still counts: roving-tabindex tabs hold focus
  // programmatically. The target guard keeps keystrokes on nested interactives (inputs,
  // editables) from activating the chassis.
  const resolvedEl = Text.parseElement(levelProp, el, defaultEl, textVariant, href);
  const ownsActivation =
    (resolvedEl === "div" || resolvedEl === "label") && tabIndex != null;
  const handleKeyDown = (e: ReactKeyboardEvent<HTMLElement>) => {
    onKeyDown?.(e);
    hold.onKeyDown(e);
    if (!ownsActivation || e.defaultPrevented) return;
    if (e.target !== e.currentTarget) return;
    if (e.key !== "Enter" && e.key !== " ") return;
    e.preventDefault();
    if (!propagateClick) e.stopPropagation();
    e.currentTarget.click();
  };

  const handleKeyUp = (e: ReactKeyboardEvent<HTMLElement>) => {
    onKeyUp?.(e);
    hold.onKeyUp(e);
  };

  const handleMouseDown = (e: ReactMouseEvent<HTMLElement>) => {
    // Preventing default on mousedown cancels a native dragstart, so skip it for
    // draggable buttons (e.g. roving-tabindex tabs that are also drag sources). The
    // cancelled default also moves focus, so skip it when a focusable descendant owns
    // the press: the chassis is not the element the browser would focus.
    if (tabIndex == -1 && draggable !== true && ownsEvent(e)) e.preventDefault();
    hold.onMouseDown(e);
  };

  Triggers.use({
    triggers: trigger,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "end" || isDisabled || preview === true) return;
      elRef.current?.click();
    },
  });

  const res = color.colorZ.safeParse(colorVal);
  const hasCustomColor =
    res.success &&
    (variant === "filled" || variant === "outlined" || variant === "shadow");
  const theme = Theming.use();

  let pStyle = style;
  if (hasCustomColor)
    pStyle = {
      ...pStyle,
      [COLOR_VARIABLE]: color.rgbString(res.data),
      [TEXT_COLOR_VARIABLE]: color.cssString(
        color.pickByContrast(res.data, theme.colors.text, theme.colors.textInverted),
      ),
    };
  if (!hold.delay.isZero)
    pStyle = { ...pStyle, [DELAY_VARIABLE]: `${hold.delay.seconds.toString()}s` };

  let size = sizeProp;
  let level = levelProp;
  if (size == null && level != null) size = Component.TEXT_LEVEL_SIZES[level];
  else if (size != null && level == null) level = Component.SIZE_TEXT_LEVELS[size];
  else if (defaultEl !== "div" && size == null) size = "medium";
  if (level == null) level = "p";

  const isLoading = status === "loading";
  const square = Text.isSquare(children);

  const shown = resolveShortcut(shortcut, command);
  const shownTrigger = resolveTriggerIndicator(triggerIndicator, trigger);

  const element = (
    <Text.Text
      el={el}
      defaultEl={defaultEl}
      direction={variant === "card" ? "y" : "x"}
      align={variant === "card" ? "start" : undefined}
      justify={variant === "card" ? "start" : undefined}
      className={CSS.cls(
        CSS.B(MODULE_CLASS),
        preventClick && CSS.BM(MODULE_CLASS, "prevent-click"),
        !preview && CSS.disabled(isDisabled),
        CSS.BM(MODULE_CLASS, variant),
        preview === true && CSS.BM(MODULE_CLASS, "preview"),
        hasCustomColor && CSS.BM(MODULE_CLASS, "custom-color"),
        reveal === true && CSS.M("reveal"),
        hold.pressed && CSS.M("pressed"),
        className,
      )}
      size={size}
      tabIndex={tabIndex}
      aria-disabled={isDisabled || undefined}
      onClick={handleClick}
      onKeyDown={handleKeyDown}
      onKeyUp={handleKeyUp}
      onMouseDown={handleMouseDown}
      style={pStyle}
      color={textColor}
      gap={size === "small" || size === "tiny" ? "small" : undefined}
      bordered={variant !== "text" && variant !== "glyph"}
      level={level}
      variant={textVariant}
      square={square}
      overflow={variant === "card" ? "wrap" : "nowrap"}
      status={status}
      href={href}
      draggable={draggable}
      ref={combinedRef}
      {...record.purgeUndefined(rest)}
    >
      {(!isLoading || !square) && children}
      {isLoading && <Icon.Loading />}
      {shown != null && (
        <Shortcut.Text
          className={CSS.B("trigger-indicator")}
          aria-label="trigger-indicator"
          aria-hidden
          command={shown}
          color={9}
          gap="tiny"
          level={text.downLevel(level)}
        />
      )}
      {shownTrigger != null && (
        <Triggers.Text
          className={CSS.B("trigger-indicator")}
          aria-label="trigger-indicator"
          aria-hidden
          trigger={shownTrigger}
          color={9}
          gap="tiny"
          level={text.downLevel(level)}
        />
      )}
      {command != null && !isDisabled && preview !== true && (
        <Command command={command} onRun={() => elRef.current?.click()} />
      )}
    </Text.Text>
  );
  if (tooltip == null) return element;
  return (
    <Tooltip.Dialog location={tooltipLocation} hide={hideTooltip}>
      {tooltip}
      {element}
    </Tooltip.Dialog>
  );
};
