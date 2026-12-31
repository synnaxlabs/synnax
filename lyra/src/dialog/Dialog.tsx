// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/dialog/Dialog.css";

import {
  type AriaAttributes,
  type KeyboardEvent,
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  type SyntheticEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";

import { CSS } from "@/css";
import { SURFACE_CLASS, useContext, useInternalContext } from "@/dialog/Frame";
import { trapTab } from "@/dialog/tabOrder";
import { PORTAL_OWNER_ATTR } from "@/dialog/useClickOutside";
import { useDropdownFocus } from "@/dialog/useDropdownFocus";
import { useModalMotion } from "@/dialog/useModalMotion";
import { type ReplacedModal, useModalPlacement } from "@/dialog/useModalPlacement";
import { Flex } from "@/flex";
import { useCombinedRefs, usePopover } from "@/hooks";
import { Portal } from "@/portal";
import { Shortcut } from "@/shortcut";
import { getRootElement } from "@/util";

/** The class of the native modal dialog around a modal surface. */
const BACKGROUND_CLASS = CSS.BE("dialog", "bg");

/** Whether the nearest dialog around the element is a modal. */
export const inModal = (el: Element): boolean =>
  el.closest(`.${SURFACE_CLASS}`)?.classList.contains(CSS.M("modal")) === true;

const notifyModalChange = (): void => {
  document.dispatchEvent(new Event(Portal.MODAL_CHANGE_EVENT));
};

/** The props that name and describe a dialog to assistive technology. */
type NameProps = Pick<
  AriaAttributes,
  "aria-label" | "aria-labelledby" | "aria-describedby"
>;

interface ModalProps
  extends PropsWithChildren, NameProps, Pick<DialogProps, "fullHeight"> {
  /** The id of the frame, so a click or focus in the modal counts as inside it. */
  owner: string;
  pending: boolean;
  /** Holds the surface in the children. */
  surfaceRef: RefObject<HTMLElement | null>;
  openRef: RefObject<boolean>;
  replacedRef: RefObject<ReplacedModal | null>;
  /** Called when the browser closes this dialog. */
  onClose: () => void;
  onKeyDown: (e: KeyboardEvent<HTMLDialogElement>) => void;
}

/**
 * The native modal dialog. Overlays in the modal portal into it. Its children mount
 * only after `showModal()`, so the browser keeps the opener to give the focus back to,
 * and a field with autoFocus can take the focus.
 */
const Modal = ({
  children,
  owner,
  pending,
  surfaceRef,
  openRef,
  replacedRef,
  fullHeight,
  onClose,
  ...rest
}: ModalProps): ReactElement => {
  const ref = useRef<HTMLDialogElement>(null);
  const [shown, setShown] = useState<HTMLDialogElement | null>(null);
  const [replaced, setReplaced] = useState<ReplacedModal | null>(null);
  const [nativeCloses, setNativeCloses] = useState(0);
  const drawn = shown != null && !pending;
  const topRef = useModalPlacement(surfaceRef, drawn, fullHeight, replaced?.top);
  // Before the effect that closes the dialog, since a closed one has no height to read.
  const heightRef = useModalMotion(surfaceRef, drawn, replaced?.height);
  // React runs this cleanup before it removes the dialog, so close() gives the focus
  // back to the opener.
  useLayoutEffect(() => {
    const dialog = ref.current;
    if (dialog == null) return;
    // The cancel command closes the modal on Escape. The browser must not also send
    // cancel, since Chromium closes the dialog on a repeated cancel.
    const handleKeyDown = (e: globalThis.KeyboardEvent): void => {
      if (e.key === "Escape" && e.target instanceof Node && dialog.contains(e.target))
        e.preventDefault();
    };
    // The browser reports a close late, so the dialog can show again before it comes.
    const handleClose = (): void => {
      if (dialog.open) return;
      notifyModalChange();
      setNativeCloses((n) => n + 1);
      onClose();
    };
    window.addEventListener("keydown", handleKeyDown);
    dialog.addEventListener("close", handleClose);
    const before = replacedRef.current;
    replacedRef.current = null;
    const opener = before?.opener ?? document.activeElement;
    const focusOpener = (): void => {
      if (opener instanceof HTMLElement || opener instanceof SVGElement)
        opener.focus({ preventScroll: true });
    };
    dialog.showModal();
    notifyModalChange();
    setShown(dialog);
    setReplaced(before);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
      // A close from here on is not the browser's, so the frame stays open.
      dialog.removeEventListener("close", handleClose);
      const height = heightRef.current;
      if (!openRef.current || height == null) {
        dialog.close();
        // The browser saw no opener, since the modal before this one held the focus.
        if (before != null) focusOpener();
        notifyModalChange();
        return;
      }
      // Another modal can take the place. close() restyles the whole page, and so does
      // the next showModal(), so the dialog stays open until React removes it.
      const left = { top: topRef.current, height, opener };
      replacedRef.current = left;
      queueMicrotask(() => {
        if (replacedRef.current !== left) return;
        replacedRef.current = null;
        // Suspense hides the dialog but leaves it in the page, which it still blocks.
        if (dialog.isConnected) dialog.close();
        // A field in the page can take the focus in the render that removes the modal.
        const { activeElement } = document;
        if (activeElement === document.body || dialog.contains(activeElement))
          focusOpener();
        notifyModalChange();
      });
    };
  }, []);
  // A pending dialog cannot take the focus, so it takes it once it draws.
  useLayoutEffect(() => {
    const dialog = ref.current;
    if (pending || dialog == null || dialog.contains(document.activeElement)) return;
    dialog.focus();
  }, [pending]);
  // The owner kept the frame open after the browser closed the dialog.
  useLayoutEffect(() => {
    const dialog = ref.current;
    if (nativeCloses === 0 || dialog == null || dialog.open) return;
    dialog.showModal();
    notifyModalChange();
  }, [nativeCloses]);
  // The cancel command closes the modal, so the browser's cancel does nothing.
  const handleCancel = (e: SyntheticEvent<HTMLDialogElement>): void =>
    e.preventDefault();
  return (
    <Flex.Box<"dialog">
      el="dialog"
      ref={ref}
      className={CSS.cls(
        BACKGROUND_CLASS,
        pending && CSS.M("pending"),
        replaced != null && CSS.M("replacing"),
      )}
      empty
      align="center"
      tabIndex={-1}
      onCancel={handleCancel}
      {...rest}
      {...{ [PORTAL_OWNER_ATTR]: owner }}
    >
      {shown != null && <Portal.Target element={shown}>{children}</Portal.Target>}
    </Flex.Box>
  );
};

/** Props for {@link Dialog}. */
export interface DialogProps extends Flex.BoxProps<"div"> {
  /**
   * The tallest a modal gets in normal use, in pixels. Set it on a modal that grows, so
   * it opens where it fits at that height. A modal that opens taller goes by its own
   * height.
   */
  fullHeight?: number;
}

interface CancelProps {
  onCancel: () => void;
}

// Provides cancel in the area of the surface, so the dialog on top wins Escape.
const Cancel = ({ onCancel }: CancelProps): null => {
  Shortcut.useCommand(Shortcut.CANCEL_COMMAND, onCancel);
  return null;
};

/**
 * The floating surface of a {@link Frame}. It mounts only while open and portals itself
 * into the nearest `Portal.Target`, or the document root outside one. A modal renders
 * in a native modal `<dialog>`, and the overlays in the modal portal into it. Any other
 * dialog shows in the top layer and takes the place right after its trigger in the tab
 * order.
 */
export const Dialog = ({
  ref: propsRef,
  style,
  className,
  bordered = true,
  rounded = "small",
  children,
  fullHeight,
  onKeyDown,
  "aria-label": ariaLabel,
  "aria-labelledby": ariaLabelledBy,
  "aria-describedby": ariaDescribedBy,
  ...rest
}: DialogProps) => {
  const {
    ref,
    id,
    targetCorner,
    dialogCorner,
    style: ctxStyle,
    trigger,
    pending,
    openOnFocusOutside,
    openRef,
    replacedRef,
  } = useInternalContext("Dialog.Dialog");
  const { visible, placed, variant, close } = useContext();
  const modal = variant === "modal";
  const surfaceRef = useRef<HTMLDivElement>(null);
  const portalTarget = Portal.useTarget();
  const dropdown = useDropdownFocus(!modal, trigger, close);
  const combinedRef = useCombinedRefs(propsRef, ref, surfaceRef, dropdown.ref);
  const handleKeyDown = (e: KeyboardEvent<HTMLDivElement>): void => {
    onKeyDown?.(e);
    dropdown.onKeyDown(e);
  };
  const handleModalKeyDown = (e: KeyboardEvent<HTMLDialogElement>): void => {
    if (surfaceRef.current != null) trapTab(e, surfaceRef.current);
  };
  usePopover(surfaceRef, visible && !modal, portalTarget);
  const dialogStyle = { ...ctxStyle, ...style };
  // The element with the dialog role carries the name: the native dialog of a modal, or
  // the surface of any other dialog.
  const name: NameProps = {
    "aria-label": ariaLabel,
    "aria-labelledby": ariaLabelledBy,
    "aria-describedby": ariaDescribedBy,
  };
  if (!visible) return null;
  const dialog = (
    <Flex.Box
      pack
      ref={combinedRef}
      y
      className={CSS.cls(
        SURFACE_CLASS,
        CSS.loc(targetCorner.x),
        CSS.loc(targetCorner.y),
        CSS.BEM("dialog", "dialog", dialogCorner.x),
        CSS.BEM("dialog", "dialog", dialogCorner.y),
        CSS.visible(placed),
        CSS.M(variant),
        className,
      )}
      rounded={rounded}
      role={modal ? undefined : "dialog"}
      popover={modal ? undefined : "manual"}
      tabIndex={modal ? undefined : -1}
      empty
      bordered={bordered}
      align="stretch"
      style={dialogStyle}
      onKeyDown={handleKeyDown}
      {...(modal ? undefined : name)}
      {...rest}
      {...{ [PORTAL_OWNER_ATTR]: id }}
    >
      {openOnFocusOutside ? (
        children
      ) : (
        <Shortcut.Area active overlay>
          <Cancel onCancel={close} />
          {children}
        </Shortcut.Area>
      )}
    </Flex.Box>
  );
  const target = portalTarget ?? getRootElement();
  if (!modal) return createPortal(dialog, target);
  return createPortal(
    <Modal
      onClose={close}
      onKeyDown={handleModalKeyDown}
      owner={id}
      pending={pending}
      surfaceRef={surfaceRef}
      openRef={openRef}
      replacedRef={replacedRef}
      fullHeight={fullHeight}
      {...name}
    >
      {dialog}
    </Modal>,
    target,
  );
};
