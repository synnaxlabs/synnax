// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type record, strings } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Dialog } from "@/dialog";
import { BorderedList, EmptyContent } from "@/select/Body";
import { Dialog as SelectDialog } from "@/select/Dialog";
import { Frame, type MultipleFrameProps, type SingleFrameProps } from "@/select/Frame";
import { MultipleTrigger, type MultipleTriggerProps } from "@/select/MultipleTrigger";
import {
  dialogLabel,
  plural,
  searchPlaceholder,
  usePlaceholder,
} from "@/select/placeholder";
import { useVisibleCount } from "@/select/registry";
import { useClosed } from "@/select/scope";
import { Search } from "@/select/Search";
import { SingleTrigger, type SingleTriggerProps } from "@/select/SingleTrigger";

type FrameOmitted =
  | "multiple"
  | "children"
  | "data"
  | "getItem"
  | "subscribe"
  | "virtual"
  | "itemHeight"
  | "overscan"
  | "onFetchMore"
  | "selectedFirst"
  | "pinned"
  | "cursor"
  | "searchText"
  | "searchVariant";

/** Props for {@link SimpleBody}. */
export interface SimpleBodyProps {
  /** Singular name of the thing being selected. It builds the placeholder and the
   * empty content. */
  resourceName: string;
  /** Singular name for the search field. It defaults to `resourceName`. */
  searchName?: string;
  /** Leaves out the search field, for a list short enough to scan. */
  searchHidden?: boolean;
  /** The options, as {@link Item}s. */
  children: ReactNode;
  /** Shown when the search hides every option. */
  emptyContent?: ReactNode;
  /**
   * Pinned below the options. A {@link Item} in it is a pinned option, which the
   * search never hides.
   */
  footer?: ReactNode;
}

interface BaseSimpleProps
  extends
    SimpleBodyProps,
    Omit<Dialog.FrameProps, "onChange" | "children" | "variant">,
    Pick<SingleTriggerProps, "disabled" | "icon" | "haulType"> {
  variant?: Dialog.FrameProps["variant"];
  /** Whether to render the trigger flat and inert, for use inside a preview. */
  preview?: boolean;
  dialogProps?: Dialog.FrameProps;
}

/** Props for a {@link Simple} that selects one option. */
export interface SingleSimpleProps<K extends record.Key>
  extends BaseSimpleProps, Omit<SingleFrameProps<K, undefined>, FrameOmitted> {
  multiple?: false;
  triggerProps?: SingleTriggerProps;
}

/** Props for a {@link Simple} that selects any number of options, shown as tags. */
export interface MultipleSimpleProps<K extends record.Key>
  extends
    BaseSimpleProps,
    Omit<MultipleFrameProps<K, undefined>, FrameOmitted | "replaceOnSingle"> {
  multiple: true;
  triggerProps?: MultipleTriggerProps<K, undefined>;
  onReselect?: never;
}

/** Props for {@link Simple}. Set `multiple` to select any number of options. */
export type SimpleProps<K extends record.Key> =
  SingleSimpleProps<K> | MultipleSimpleProps<K>;

type EmptyProps = Pick<SimpleBodyProps, "resourceName" | "emptyContent">;

const OpenEmpty = ({ resourceName, emptyContent }: EmptyProps): ReactNode => {
  const count = useVisibleCount();
  if (count > 0) return null;
  return <EmptyContent resourceName={resourceName} emptyContent={emptyContent} />;
};

const Empty = (props: EmptyProps): ReactNode =>
  useClosed() ? null : <OpenEmpty {...props} />;

/**
 * The search field and the list of a {@link Simple}. Use it inside `Select.Dialog` when
 * fixed options need their own trigger, such as an item of a menu.
 */
export const SimpleBody = ({
  resourceName,
  searchName = resourceName,
  searchHidden,
  children,
  emptyContent,
  footer,
}: SimpleBodyProps): ReactElement => (
  <>
    {!searchHidden && <Search placeholder={searchPlaceholder(searchName)} />}
    <BorderedList footer={footer}>
      {children}
      <Empty resourceName={resourceName} emptyContent={emptyContent} />
    </BorderedList>
  </>
);

/**
 * A dropdown that selects one of a few fixed options, given as {@link Item} children.
 * With `multiple`, it selects any number of them and shows each as a tag. Its search
 * filters the options by their text.
 *
 * @example
 * <Select.Simple resourceName="mode" value={mode} onChange={setMode}>
 *   <Select.Item itemKey="fast">Fast</Select.Item>
 *   <Select.Item itemKey="slow">Slow</Select.Item>
 * </Select.Simple>
 */
export const Simple = <K extends record.Key>({
  resourceName,
  searchName,
  searchHidden,
  value,
  onChange,
  multiple,
  allowNone,
  autoSelectOnNone,
  initialHover,
  keysActive,
  moveX,
  closeDialogOnSelect,
  onReselect,
  children,
  emptyContent,
  footer,
  haulType,
  disabled,
  icon,
  variant = "connected",
  preview,
  triggerProps,
  dialogProps,
  ...rest
}: SimpleProps<K>): ReactElement => {
  const placeholder = usePlaceholder(
    multiple === true ? plural(resourceName) : resourceName,
  );
  const label = strings.capitalize(
    multiple === true ? plural(resourceName) : resourceName,
  );
  const triggerBase = {
    haulType,
    icon,
    placeholder,
    disabled,
    preview,
    "aria-label": label,
  };
  const selection = {
    allowNone,
    autoSelectOnNone,
    initialHover,
    keysActive,
    moveX,
    closeDialogOnSelect: closeDialogOnSelect ?? multiple !== true,
  };
  const dialog = (
    <SelectDialog
      aria-label={dialogLabel(triggerProps?.["aria-label"] ?? label)}
      {...dialogProps}
    >
      <SimpleBody
        resourceName={resourceName}
        searchName={searchName}
        searchHidden={searchHidden}
        emptyContent={emptyContent}
        footer={footer}
      >
        {children}
      </SimpleBody>
    </SelectDialog>
  );
  return (
    <Dialog.Frame {...rest} variant={variant}>
      {multiple === true ? (
        <Frame<K, undefined> multiple value={value} onChange={onChange} {...selection}>
          <MultipleTrigger<K, undefined> {...triggerBase} {...triggerProps} />
          {dialog}
        </Frame>
      ) : (
        <Frame<K, undefined>
          value={value}
          onChange={onChange}
          onReselect={onReselect}
          {...selection}
        >
          <SingleTrigger {...triggerBase} clearable={allowNone} {...triggerProps} />
          {dialog}
        </Frame>
      )}
    </Dialog.Frame>
  );
};
