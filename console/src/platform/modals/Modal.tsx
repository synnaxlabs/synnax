// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Modal as Base } from "@synnaxlabs/lyra/modal";
import { Errors as PErrors } from "@synnaxlabs/pluto";
import { TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useLayoutEffect, useRef, useState } from "react";

import { Errors } from "@/platform/errors";
import { useConfirm } from "@/platform/modals/useConfirm";
import type { Session } from "@/session";

const [BusyContext, useSetBusy] = context.create<Session.Modals.Entry["setBusy"]>({
  displayName: "Modals.BusyContext",
  defaultValue: () => {},
});

/**
 * Keeps the modal open while busy is true: Escape, the close trigger, and a click
 * outside do nothing. Call it with the modal's save state, and disable its cancel
 * button with the same value. The modal is busy while any of its callers is. Does
 * nothing outside a modal.
 */
export const useBusy = (busy: boolean): void => {
  const setBusy = useSetBusy();
  // A layout effect marks the modal busy before the browser handles another key press.
  useLayoutEffect(() => {
    if (!busy) return;
    setBusy(true);
    return () => setBusy(false);
  }, [busy, setBusy]);
};

const [ShownContext, useSetShown] = context.create<Session.Modals.Entry["setShown"]>({
  displayName: "Modals.ShownContext",
  defaultValue: () => {},
});

/**
 * Tells that the modal shows the state of the resources, so a notification rule can
 * leave that state to it. Does nothing outside a modal.
 */
export const useShown = (ids: resource.ID[]): void => {
  const setShown = useSetShown();
  useLayoutEffect(() => {
    setShown(ids);
    return () => setShown([]);
  }, [ids, setShown]);
};

/** The longest a modal stays pending. An open modal blocks the page. */
const PENDING_LIMIT = TimeSpan.milliseconds(300);

interface PendingContextValue {
  setPending: (pending: boolean) => void;
  drawn: boolean;
}

const [PendingContext, usePendingContext] = context.create<PendingContextValue>({
  displayName: "Modals.PendingContext",
  defaultValue: { setPending: () => {}, drawn: true },
});

/**
 * Keeps the modal unseen while pending is true, for content that waits for its first
 * data: the modal holds the page and Escape, but it draws nothing and assistive
 * technology skips it. Escape closes it, and a click on the page does nothing. It draws
 * once pending turns false, or 300 ms after it opens. Does nothing outside a modal.
 * @returns whether the modal draws, so the content can take the focus once it does.
 */
export const usePending = (pending: boolean): boolean => {
  const { setPending, drawn } = usePendingContext();
  // A layout effect hides the modal before the browser draws it.
  useLayoutEffect(() => {
    if (!pending) return;
    setPending(true);
    return () => setPending(false);
  }, [pending, setPending]);
  return drawn;
};

const [UnsavedContext, useSetUnsaved] = context.create<
  (unsaved: (() => boolean) | undefined) => void
>({ displayName: "Modals.UnsavedContext", defaultValue: () => {} });

/**
 * When unsaved returns true, Escape, the close trigger, and a click outside ask the
 * user to discard before the modal closes. A close that the content calls, as after a
 * save, does not ask. Does nothing outside a modal.
 */
export const useUnsaved = (unsaved: () => boolean): void => {
  const setUnsaved = useSetUnsaved();
  useLayoutEffect(() => {
    setUnsaved(unsaved);
    return () => setUnsaved(undefined);
  }, [unsaved, setUnsaved]);
};

// The content draws its own surface, so a fallback in its place needs one too.
const Fallback = (props: PErrors.FallbackProps): ReactElement => (
  <Base.Frame aria-label="Error">
    <Errors.Diagnostics {...props} />
  </Base.Frame>
);

const [DismissContext, useDismissContext] = context.create<() => Promise<boolean>>({
  displayName: "Modals.DismissContext",
  providerName: "Modals.Modal",
});

/**
 * @returns a function that closes the modal as its close trigger does, for a cancel
 * button. It asks first when the modal has unsaved edits, and does nothing while busy.
 * It resolves whether the modal closed.
 */
export const useDismiss = (): (() => Promise<boolean>) =>
  useDismissContext("Modals.useDismiss");

interface ModalProps extends Session.Modals.Entry {}

export const Modal = ({
  dismiss,
  render,
  setBusy,
  setGuard,
  setShown,
}: ModalProps): ReactElement => {
  const confirm = useConfirm();
  const confirmDiscard = async () =>
    (await confirm({
      message: "Discard unsaved edits?",
      description: "If you close now, you lose the edits since the last save.",
      confirm: { label: "Discard" },
      cancel: { label: "Keep editing" },
      title: "Discard edits",
    })) === true;
  const setUnsaved = (unsaved: (() => boolean) | undefined) =>
    setGuard(
      unsaved == null ? undefined : async () => !unsaved() || (await confirmDiscard()),
    );
  const handleDismiss = () => void dismiss();
  const busyCallers = useRef(0);
  const handleBusy = (busy: boolean) => {
    busyCallers.current += busy ? 1 : -1;
    setBusy(busyCallers.current > 0);
  };
  const [pending, setPending] = useState(false);
  const [expired, setExpired] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setExpired(true), PENDING_LIMIT.milliseconds);
    return () => clearTimeout(timer);
  }, []);
  const hidden = pending && !expired;
  return (
    <Dialog.Frame
      variant="modal"
      visible
      pending={hidden}
      onVisibleChange={handleDismiss}
      background={0}
    >
      <PendingContext value={{ setPending, drawn: !hidden }}>
        <BusyContext value={handleBusy}>
          <ShownContext value={setShown}>
            <UnsavedContext value={setUnsaved}>
              <DismissContext value={dismiss}>
                <PErrors.SuspenseBoundary FallbackComponent={Fallback}>
                  {render()}
                </PErrors.SuspenseBoundary>
              </DismissContext>
            </UnsavedContext>
          </ShownContext>
        </BusyContext>
      </PendingContext>
    </Dialog.Frame>
  );
};
Modal.displayName = "Modal";
