// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, location, type state as xstate, type xy } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type ReactElement,
  type RefCallback,
  type RefObject,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import type { Component } from "@/component";
import { context } from "@/context";
import { CSS } from "@/css";
import { contains, PORTAL_ID_ATTR, useClickOutside } from "@/dialog/useClickOutside";
import type { ReplacedModal } from "@/dialog/useModalPlacement";
import { Flex } from "@/flex";
import { useCombinedRefs, useResize, useSyncedRef, useWindowResize } from "@/hooks";
import { CONTEXT_MENU_CLASS } from "@/menu/types";
import { position } from "@/position";
import { state } from "@/state";

/**
 * How a dialog attaches to its trigger.
 *
 * - `connected`: butts against the trigger and matches its width, but never narrower
 *   than its CSS min-width.
 * - `floating`: sits near the trigger at its own width, up to
 *   `--pluto-dialog-max-width`.
 * - `modal`: centers over the page behind a backdrop.
 */
export type Variant = "connected" | "floating" | "modal";

/** Props for the {@link Frame} component. */
export interface FrameProps extends Omit<
  Flex.BoxProps,
  "ref" | "reverse" | "size" | "empty"
> {
  initialVisible?: boolean;
  /** Set it to control visibility from outside. The frame owns it when left unset. */
  visible?: boolean;
  onVisibleChange?: xstate.Setter<boolean>;
  /** Pins the dialog to one corner pairing instead of choosing one that fits. */
  location?: position.LocationPreference;
  /**
   * @returns how far the dialog moves out past each edge it aligns with on the target,
   * read from the open dialog each time the frame places it.
   */
  alignOffset?: (dialog: HTMLElement) => xy.Crude;
  /**
   * The least width in pixels that a dialog beside its target can take. A dialog wider
   * than the room beside its target narrows to that room, down to this width, and so
   * never covers the target. With less room, or by default, it keeps its width and can
   * cover the target.
   */
  minBesideWidth?: (dialog: HTMLElement) => number;
  variant?: Variant;
  maxHeight?: Component.Size | number;
  /**
   * Keeps an open modal unseen while true, for content that waits for its first data.
   * The modal holds the page and the cancel command, but it draws nothing and assistive
   * technology skips it. A click on the page does nothing. It takes the focus once
   * pending turns false. The page is blocked while it is true, so keep it short.
   */
  pending?: boolean;
  /**
   * Places the dialog against this element instead of the frame's own box, for a dialog
   * that opens on an element it does not wrap. The frame then takes no space.
   */
  anchor?: HTMLElement | null;
  /**
   * Whether the dialog stays open when the focus lands outside it, for a message that
   * opens as its field loses the focus. The dialog then takes no key from the page. A
   * click or a key press outside, or Escape, closes it and still acts where it lands.
   * Defaults to false.
   */
  openOnFocusOutside?: boolean;
}

interface State {
  targetCorner: location.XY;
  dialogCorner: location.XY;
  style: CSSProperties;
}

const ZERO_STATE: State = {
  targetCorner: location.BOTTOM_LEFT,
  dialogCorner: location.BOTTOM_LEFT,
  style: {},
};

/** State the enclosing {@link Frame} publishes to its trigger and dialog. */
export interface ContextValue {
  close: () => void;
  open: () => void;
  toggle: () => void;
  /**
   * Opens the dialog at `target`, a part of the trigger such as a tag, or closes it if
   * it is open there. While open, the dialog keeps its first x until the window
   * resizes, so a change to the tags never moves it sideways.
   */
  toggleAt: (target: HTMLElement) => void;
  visible: boolean;
  /** Whether the dialog is open and placed, at the height it shows at. */
  placed: boolean;
  variant: Variant;
  /** The corner of the trigger the dialog opens from. */
  location: location.XY;
  /**
   * Holds the element that opens the dialog, which a dropdown gives the focus back to.
   * {@link Trigger} sets it, so only a custom trigger needs to.
   */
  triggerRef: RefCallback<HTMLElement>;
}

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: {
    close: () => {},
    location: location.BOTTOM_LEFT,
    open: () => {},
    toggle: () => {},
    toggleAt: () => {},
    variant: "floating",
    visible: false,
    placed: false,
    triggerRef: () => {},
  },
  displayName: "Dialog.Context",
});
export { useContext };

interface InternalContextValue extends Pick<
  State,
  "targetCorner" | "dialogCorner" | "style"
> {
  pending: boolean;
  openOnFocusOutside: boolean;
  ref: RefCallback<HTMLDivElement>;
  /** Ties the portaled dialog back to this frame for click-outside checks. */
  id: string;
  /** The element that `triggerRef` holds. */
  trigger: RefObject<HTMLElement | null>;
  /** Whether the frame is open. It turns false before a modal that closes goes away. */
  openRef: RefObject<boolean>;
  /** The modal that another one replaces, during the render that does it. */
  replacedRef: RefObject<ReplacedModal | null>;
  /** Counts what keeps the dialog open under a modal. */
  staysRef: RefObject<number>;
}

const [InternalContext, useInternalContext] = context.create<InternalContextValue>({
  displayName: "Dialog.InternalContext",
  providerName: "Dialog.Frame",
});

export { useInternalContext };

/**
 * Keeps the enclosing dialog open under a modal that opens over it, such as one that
 * confirms an edit in the dialog. Without it, the dialog closes once the modal takes
 * the focus.
 */
export const useStayUnderModal = (stay: boolean): void => {
  const { staysRef } = useInternalContext("Dialog.useStayUnderModal");
  useEffect(() => {
    if (!stay) return;
    staysRef.current++;
    return () => {
      staysRef.current--;
    };
  }, [stay, staysRef]);
};

// Whether the target is in a modal that opened over the frame.
const inModalOver = (frame: Element, target: Element): boolean => {
  const modal = target.closest("dialog");
  return modal != null && !modal.contains(frame);
};

const FRAME_CLASS = CSS.BE("dialog", "frame");
export const SURFACE_CLASS = CSS.BE("dialog", "dialog");
const OPEN_EVENT_NAME = "open-dialog";

/**
 * Opens the {@link Frame} with the given id, for code that does not render it, such as
 * a command or a context menu.
 *
 * @throws {Error} if no frame has the id.
 */
export const open = (id: string): void => {
  const frame = document.getElementById(id);
  if (frame == null || !frame.classList.contains(FRAME_CLASS))
    throw new Error(`no dialog frame has the id ${id}`);
  frame.dispatchEvent(new Event(OPEN_EVENT_NAME));
};

/** The gap in pixels a dialog keeps from the window edges. */
const WINDOW_MARGIN = 6;

const contextMenus = (): HTMLElement[] =>
  Array.from(document.getElementsByClassName(CONTEXT_MENU_CLASS)) as HTMLElement[];

// The content of a submenu portals out of its context menu but still belongs to it.
const inContextMenu = (target: Element): boolean =>
  contextMenus().some((menu) => contains(menu, target));

/** Compares width too, since a wider dialog clamps further from the window edge. */
const positionsEqual = (next: box.Box, prev?: box.Box | null): boolean => {
  if (prev == null) return false;
  return (
    Math.abs(box.left(next) - box.left(prev)) <= 1 &&
    Math.abs(box.top(next) - box.top(prev)) <= 1 &&
    Math.abs(box.width(next) - box.width(prev)) <= 1
  );
};

const AVAILABLE_WIDTH = CSS.variable("dialog-available-width");

/** @returns the layout size the dialog takes when it can be as wide as maxWidth. */
const measure = (dialog: HTMLElement, maxWidth: number): box.Box => {
  const current = dialog.style.getPropertyValue(AVAILABLE_WIDTH);
  const capped = current !== "" && parseFloat(current) < maxWidth;
  if (capped) dialog.style.setProperty(AVAILABLE_WIDTH, `${maxWidth}px`);
  const { offsetWidth, offsetHeight } = dialog;
  if (capped) dialog.style.setProperty(AVAILABLE_WIDTH, current);
  return box.construct(0, 0, offsetWidth, offsetHeight);
};

const BELOW: position.Preference[] = [
  {
    targetCorner: location.BOTTOM_LEFT,
    dialogCorner: location.TOP_LEFT,
  },
  {
    targetCorner: location.BOTTOM_RIGHT,
    dialogCorner: location.TOP_RIGHT,
  },
];

const ABOVE: position.Preference[] = [
  {
    targetCorner: location.TOP_LEFT,
    dialogCorner: location.BOTTOM_LEFT,
  },
  {
    targetCorner: location.TOP_RIGHT,
    dialogCorner: location.BOTTOM_RIGHT,
  },
];

const PREFERENCES: position.LocationPreference[] = [
  BELOW[0],
  ABOVE[0],
  BELOW[1],
  ABOVE[1],
  {
    targetCorner: location.TOP_RIGHT,
    dialogCorner: location.TOP_LEFT,
  },
];

interface OpenProps {
  visible: boolean;
  openRef: RefObject<boolean>;
}

/**
 * Holds whether the frame is open. React cleans up in the order of the tree, so this
 * comes before the modal, which reads it as it goes away.
 */
const Open = ({ visible, openRef }: OpenProps): null => {
  useLayoutEffect(() => {
    if (!visible) return;
    openRef.current = true;
    return () => {
      openRef.current = false;
    };
  }, [visible]);
  return null;
};

/**
 * Pairs a {@link Trigger} with a {@link Dialog}, owning whether it is open and placing
 * it in whatever space the viewport leaves. A dialog that is not modal closes when a
 * click or the focus lands outside it and its trigger.
 *
 * @example
 * <Dialog.Frame>
 *   <Dialog.Trigger>Open</Dialog.Trigger>
 *   <Dialog.Dialog>{content}</Dialog.Dialog>
 * </Dialog.Frame>
 */
export const Frame = ({
  children,
  location: propsLocation,
  alignOffset,
  minBesideWidth,
  onPointerEnter,
  className,
  variant = "floating",
  maxHeight,
  initialVisible = false,
  visible: propsVisible,
  onVisibleChange: propsOnVisibleChange,
  pending = false,
  anchor,
  openOnFocusOutside = false,
  ...rest
}: FrameProps): ReactElement => {
  const [visible, setVisible] = state.usePassthrough({
    initial: initialVisible,
    value: propsVisible,
    onChange: propsOnVisibleChange,
  });
  // Read through a ref, so a caller's onVisibleChange can change identity without
  // re-subscribing the outside-click and focus listeners below.
  const setVisibleRef = useSyncedRef(setVisible);
  // The part of the trigger the dialog opened against, if not the whole frame.
  const [openedAt, setOpenedAt] = useState<HTMLElement | null>(null);
  // The x a dialog opened at a tag keeps, and the tag's last box for when it goes.
  const heldLeft = useRef<number | null>(null);
  const openedAtBox = useRef<box.Box>(box.ZERO);
  const prevLocationPreference = useRef<position.Preference | undefined>(undefined);
  const close = () => setVisibleRef.current(false);
  const open = () => {
    setOpenedAt(null);
    setVisibleRef.current(true);
  };
  const toggle = () => {
    setOpenedAt(null);
    setVisibleRef.current((prev) => !prev);
  };
  const toggleAt = (target: HTMLElement) => {
    if (visible && openedAt === target) return close();
    heldLeft.current = null;
    prevLocationPreference.current = undefined;
    setOpenedAt(target);
    setVisibleRef.current(true);
  };
  const anchorEl = anchor ?? openedAt;

  const id = useId();
  const visibleRef = useSyncedRef(visible);
  const targetRef = useRef<HTMLDivElement>(null);
  const prevBox = useRef<box.Box | undefined>(undefined);
  const prevWindowBox = useRef<box.Box | undefined>(undefined);
  const prevAvailableHeight = useRef<number | undefined>(undefined);
  const dialogRef = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLElement | null>(null);
  const openRef = useRef(false);
  const replacedRef = useRef<ReplacedModal | null>(null);
  const staysRef = useRef(0);
  const staysUnder = (target: EventTarget | null): boolean =>
    staysRef.current > 0 &&
    targetRef.current != null &&
    target instanceof Element &&
    inModalOver(targetRef.current, target);
  const triggerRef = (el: HTMLElement | null) => {
    trigger.current = el;
  };

  const [{ targetCorner, dialogCorner, style }, setState] = useState<State>(ZERO_STATE);

  const calculatePosition = () => {
    const targetEl = anchorEl ?? targetRef.current;
    if (targetEl == null || dialogRef.current == null || !visibleRef.current) return;
    let target = box.construct(targetEl);
    const atTag = targetEl === openedAt;
    // The tag can go or fold into the count as the dialog changes the value.
    if (atTag && box.areaIsZero(target)) target = openedAtBox.current;
    else if (atTag) openedAtBox.current = target;
    else if (box.areaIsZero(target)) return close();

    const windowBox = box.construct(0, 0, window.innerWidth, window.innerHeight);
    let availableWidth = box.width(windowBox) - 2 * WINDOW_MARGIN;
    // Layout size, not the painted box: the entrance animation scales the dialog. A
    // dialog that an earlier placement narrowed can now have room for its whole width.
    let dialog = measure(dialogRef.current, availableWidth);
    if (variant === "connected") {
      // A CSS min-width widens a connected dialog past a narrow trigger.
      const minWidth = parseFloat(getComputedStyle(dialogRef.current).minWidth);
      const width = Math.max(box.width(target), Number.isNaN(minWidth) ? 0 : minWidth);
      dialog = box.resize(dialog, "x", width);
    }
    let prefer = PREFERENCES;
    if (prevLocationPreference.current != null)
      prefer = [prevLocationPreference.current, ...PREFERENCES];
    // A dialog at its height limit fits on either side, so the side with more room
    // leads.
    if (
      prevAvailableHeight.current != null &&
      box.height(dialog) >= prevAvailableHeight.current - 1
    ) {
      const roomAbove = box.top(target);
      const roomBelow = box.height(windowBox) - box.bottom(target);
      if (roomAbove !== roomBelow)
        prefer = [...(roomAbove > roomBelow ? ABOVE : BELOW), ...prefer];
    }
    const { adjustedDialog, ...locations } = position.position({
      target,
      dialog,
      container: windowBox,
      prefer,
      initial: propsLocation,
      offset: 3,
      alignOffset: alignOffset?.(dialogRef.current),
    });
    prevLocationPreference.current = locations;
    const { targetCorner, dialogCorner } = locations;
    let roundedDialog = box.round(adjustedDialog);
    if (minBesideWidth != null && targetCorner.x !== dialogCorner.x) {
      const onRight = targetCorner.x === "right";
      const room = onRight
        ? box.width(windowBox) - WINDOW_MARGIN - box.left(roundedDialog)
        : box.right(roundedDialog) - WINDOW_MARGIN;
      const excess = box.width(roundedDialog) - room;
      if (excess > 0 && room >= minBesideWidth(dialogRef.current)) {
        availableWidth = room;
        roundedDialog = box.construct(
          box.left(roundedDialog) + (onRight ? 0 : excess),
          box.top(roundedDialog),
          box.width(roundedDialog) - excess,
          box.height(roundedDialog),
        );
      }
    }
    if (atTag) {
      const left = heldLeft.current ?? box.left(roundedDialog);
      heldLeft.current = left;
      roundedDialog = box.translate(roundedDialog, "x", left - box.left(roundedDialog));
    }
    if (
      positionsEqual(roundedDialog, prevBox.current) &&
      prevWindowBox.current != null &&
      box.equals(windowBox, prevWindowBox.current)
    )
      return;
    prevBox.current = roundedDialog;
    prevWindowBox.current = windowBox;
    const windowWidth = box.width(windowBox);
    const windowHeight = box.height(windowBox);
    const style: CSSProperties & Record<string, string | number> = {};
    style.left = Math.max(
      WINDOW_MARGIN,
      Math.min(
        box.left(roundedDialog),
        windowWidth - WINDOW_MARGIN - box.width(roundedDialog),
      ),
    );
    let availableHeight: number;
    if (targetCorner.y === "top" && dialogCorner.x === targetCorner.x) {
      const bottom = Math.max(WINDOW_MARGIN, windowHeight - box.bottom(roundedDialog));
      style.bottom = bottom;
      availableHeight = windowHeight - bottom - WINDOW_MARGIN;
    } else {
      const top = Math.max(WINDOW_MARGIN, box.top(roundedDialog));
      style.top = top;
      availableHeight = windowHeight - top - WINDOW_MARGIN;
    }
    prevAvailableHeight.current = availableHeight;
    style[AVAILABLE_WIDTH] = `${availableWidth}px`;
    style[CSS.variable("dialog-available-height")] = `${availableHeight}px`;
    if (variant === "connected") style.width = box.width(roundedDialog);
    if (typeof maxHeight === "number")
      style[CSS.variable("dialog-max-height")] = `${maxHeight}px`;
    setState((prev) => ({ ...prev, targetCorner, dialogCorner, style }));
  };

  // A closed dialog drops its placement, so it opens again hidden until it is placed,
  // and picks its side again. An update that changes nothing can still render the
  // dialog, so none is queued.
  const hasPlacement = Object.keys(style).length > 0;
  useEffect(() => {
    if (visible) return;
    prevBox.current = undefined;
    prevLocationPreference.current = undefined;
    if (hasPlacement) setState((prev) => ({ ...prev, style: {} }));
  }, [visible, hasPlacement]);

  // A modal places itself.
  const watched = visible && variant !== "modal";
  const resizeDialogRef = useResize(calculatePosition, { enabled: watched });
  const combinedDialogRef = useCombinedRefs(dialogRef, resizeDialogRef);

  const resizeTargetRef = useResize(calculatePosition, { enabled: watched });
  const combinedTargetRef = useCombinedRefs(targetRef, resizeTargetRef);

  const resizeAnchorRef = useResize(calculatePosition, { enabled: watched });
  useEffect(() => resizeAnchorRef(anchorEl), [anchorEl, resizeAnchorRef]);

  useEffect(() => {
    const frame = targetRef.current;
    if (frame == null) return;
    frame.addEventListener(OPEN_EVENT_NAME, open);
    return () => frame.removeEventListener(OPEN_EVENT_NAME, open);
  }, [open]);

  // The kept side stops the dialog from jumping as its own size changes. A new window
  // size can free the side it had before, so the side is picked again.
  useWindowResize(
    () => {
      heldLeft.current = null;
      prevLocationPreference.current = undefined;
      calculatePosition();
    },
    { enabled: watched },
  );

  const exclude = (e: MouseEvent) => {
    if (!visibleRef.current || dialogRef.current == null || targetRef.current == null)
      return true;
    if (variant !== "modal") {
      if (staysUnder(e.target)) return true;
      const dialog = dialogRef.current;
      const visibleChildren = dialog.getElementsByClassName(CSS.visible(true));
      let exclude = visibleChildren != null && visibleChildren.length > 0;
      if (!exclude) {
        const isTrigger = targetRef.current.contains(e.target as Node);
        exclude = isTrigger;
      }
      const contextMenus = document.getElementsByClassName(CONTEXT_MENU_CLASS);
      if (contextMenus.length > 0) exclude = true;
      if (!exclude) e.stopImmediatePropagation();
      return exclude;
    }
    // Only a click on the native dialog around the surface, which is the backdrop.
    return e.target !== dialogRef.current.parentElement;
  };

  useClickOutside({ ref: dialogRef, exclude, onClickOutside: close });

  useEffect(() => {
    if (!visible || variant === "modal" || openOnFocusOutside) return;
    // A window that comes back gives the focus to the same element again.
    let last = document.activeElement;
    const handleFocusIn = ({ target }: FocusEvent): void => {
      const frame = targetRef.current;
      const moved = target !== last;
      last = target instanceof Element ? target : null;
      if (
        !moved ||
        frame == null ||
        !(target instanceof Element) ||
        contains(frame, target) ||
        anchor?.contains(target) === true ||
        staysUnder(target) ||
        // A context menu opened over the dialog acts on it, and so do its submenus.
        inContextMenu(target) ||
        // A dialog in a context menu closes with the menu, since a chosen item gives
        // the focus back before it acts.
        inContextMenu(frame)
      )
        return;
      close();
    };
    document.addEventListener("focusin", handleFocusIn);
    return () => document.removeEventListener("focusin", handleFocusIn);
  }, [visible, variant, anchor, openOnFocusOutside, close]);

  useEffect(() => {
    if (!visible || !openOnFocusOutside) return;
    const handleKeyDown = ({ key, target }: KeyboardEvent): void => {
      const frame = targetRef.current;
      if (key !== "Escape" && frame != null && contains(frame, target as Node)) return;
      close();
    };
    // Captured, since a field stops the Escape that it takes.
    document.addEventListener("keydown", handleKeyDown, true);
    return () => document.removeEventListener("keydown", handleKeyDown, true);
  }, [visible, openOnFocusOutside, close]);

  const internalContextValue: InternalContextValue = {
    ref: combinedDialogRef,
    id,
    trigger,
    openRef,
    replacedRef,
    targetCorner,
    dialogCorner,
    style,
    pending,
    openOnFocusOutside,
    staysRef,
  };

  const ctxValue = {
    close,
    open,
    toggle,
    toggleAt,
    visible,
    placed: visible && (variant === "modal" || hasPlacement),
    onPointerEnter,
    variant,
    location: targetCorner,
    triggerRef,
  };

  return (
    <Context value={ctxValue}>
      <InternalContext value={internalContextValue}>
        <Open visible={visible} openRef={openRef} />
        <Flex.Box
          {...rest}
          {...{ [PORTAL_ID_ATTR]: id }}
          ref={combinedTargetRef}
          className={CSS.cls(
            className,
            FRAME_CLASS,
            anchor != null && CSS.M("anchored"),
            CSS.visible(visible),
            CSS.M(variant),
            CSS.loc(targetCorner.x),
            CSS.loc(targetCorner.y),
            CSS.BEM("dialog", "dialog", dialogCorner.x),
            CSS.BEM("dialog", "dialog", dialogCorner.y),
          )}
          y
          reverse={targetCorner.y === "top"}
        >
          {children}
        </Flex.Box>
      </InternalContext>
    </Context>
  );
};
Frame.displayName = "Dialog.Frame";
