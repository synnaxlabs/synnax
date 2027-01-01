// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/form/OptionalSection.css";

import { deep } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { Caret } from "@/caret";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Flex } from "@/flex";
import { type ContextValue, useContext } from "@/form/Context";
import { Text } from "@/text";

export interface OptionalSectionProps extends PropsWithChildren {
  title: string;
  /** The paths of the fields in the section. */
  paths: deep.Target<unknown>[];
  /** Says what the fields hold now, in a few words, such as "1s timeout". */
  summarize: (get: ContextValue["get"]) => string;
  /** The values of a new form. A field that differs from them counts as changed. */
  defaults: object;
  /** Whether a check of the section as a whole failed. Opens it like a field error. */
  failed?: boolean;
}

/**
 * A group of fields that work when nobody touches them, inside stacked `Sections`. It
 * starts closed. Its header then says what the fields hold and how many differ from the
 * defaults. It opens when one of its fields has an error or `failed` is set, and cannot
 * close until both are gone. Its caret hangs 3.5rem into the margin before the title.
 * Set `--pluto-form-label-column` to fit its labels, so no control moves when it opens.
 */
export const OptionalSection = ({
  title,
  paths,
  summarize,
  defaults,
  failed = false,
  children,
}: OptionalSectionProps): ReactElement => {
  const { bind, get, getStatuses } = useContext(undefined, "Form.OptionalSection");
  const [open, setOpen] = useState(false);
  const bodyRef = useRef<HTMLDivElement>(null);
  const getSummary = (): string => summarize(get);
  const getChanged = (): number =>
    paths.filter((path) => {
      const value = get(path, { optional: true })?.value;
      const initial = deep.get(defaults, String(path));
      return !deep.equal(value ?? null, initial ?? null);
    }).length;
  const getInvalid = (): boolean =>
    getStatuses().some(
      ({ key, variant }) =>
        variant === "error" &&
        key != null &&
        paths.some((path) => deep.pathsMatch(key, String(path))),
    );
  const summary = useSyncExternalStore(bind, getSummary, getSummary);
  const changed = useSyncExternalStore(bind, getChanged, getChanged);
  const fieldInvalid = useSyncExternalStore(bind, getInvalid, getInvalid);
  const invalid = failed || fieldInvalid;
  // Kept open past the error, so a fix does not close the section around the field.
  if (invalid && !open) setOpen(true);
  useLayoutEffect(() => {
    if (open) bodyRef.current?.scrollIntoView({ block: "nearest" });
  }, [open]);
  return (
    <Flex.Box className={CSS.B("form-section")} empty>
      <button
        type="button"
        className={CSS.cls(
          CSS.BE("form-section", "header"),
          CSS.B("form-optional-section"),
        )}
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <Caret.Disclosure open={open} />
        <Text.Text level="h5" weight={500} color={11}>
          {title}
        </Text.Text>
        {!open && (
          <Text.Text
            level="small"
            overflow="fade"
            className={CSS.BE("form-optional-section", "summary")}
          >
            {summary}
          </Text.Text>
        )}
        {!open && changed > 0 && (
          <Text.Text
            level="small"
            color={11}
            className={CSS.BE("form-optional-section", "changed")}
          >
            {changed} changed
          </Text.Text>
        )}
      </button>
      {open && (
        <div
          ref={bodyRef}
          className={CSS.cls(
            CSS.BE("form-section", "body"),
            CSS.BE("form-optional-section", "body"),
            Dialog.STACK_CLASS,
          )}
        >
          {children}
        </div>
      )}
    </Flex.Box>
  );
};
