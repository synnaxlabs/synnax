// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type record, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Dialog } from "@/dialog";
import type { List } from "@/list";
import { Body, type BodyProps } from "@/select/Body";
import { Dialog as SelectDialog, type DialogProps } from "@/select/Dialog";
import { Frame, type SingleFrameProps } from "@/select/Frame";
import { dialogLabel, usePlaceholder } from "@/select/placeholder";
import { SingleTrigger, type SingleTriggerProps } from "@/select/SingleTrigger";

export interface SingleProps<
  K extends record.Key,
  E extends record.Keyed<K> | undefined,
>
  extends
    Omit<
      SingleFrameProps<K, E>,
      "multiple" | "children" | "selectedFirst" | "searchText"
    >,
    Pick<
      BodyProps<K>,
      "emptyContent" | "status" | "onSearch" | "actions" | "footer" | "fixedItems"
    >,
    Omit<Dialog.FrameProps, "onChange" | "children" | "variant">,
    Pick<SingleTriggerProps, "disabled" | "icon" | "haulType">,
    Pick<DialogProps, "menu" | "hasMenu" | "closeOnMenuItem">,
    Pick<List.ItemsProps<K>, "children"> {
  /** Singular name of the thing being selected. It builds the placeholder and the
   * empty and error content. */
  resourceName: string;
  variant?: Dialog.FrameProps["variant"];
  /** Whether to render the trigger flat and inert, for use inside a preview. */
  preview?: boolean;
  triggerProps?: SingleTriggerProps;
  dialogProps?: Dialog.FrameProps;
}

/**
 * A dropdown that selects one entry. Pass `data` and `getItem` from a list data hook,
 * and a `children` render prop for the item.
 *
 * @example
 * <Select.Single resourceName="Channel" value={key} onChange={setKey} {...listProps} />
 */
export const Single = <K extends record.Key, E extends record.Keyed<K> | undefined>({
  resourceName,
  onChange,
  value,
  allowNone,
  emptyContent,
  haulType,
  data,
  getItem,
  subscribe,
  itemHeight,
  onFetchMore,
  disabled,
  onSearch,
  status,
  icon,
  children,
  variant = "connected",
  preview,
  actions,
  footer,
  fixedItems,
  dialogProps,
  triggerProps,
  menu,
  hasMenu,
  closeOnMenuItem,
  virtual = true,
  closeDialogOnSelect = true,
  onReselect,
  autoSelectOnNone,
  initialHover,
  searchVariant,
  keysActive,
  cursor,
  moveX,
  pinned,
  overscan,
  ...rest
}: SingleProps<K, E>): ReactElement => {
  const placeholder = usePlaceholder(resourceName);
  const label = strings.capitalize(resourceName);
  return (
    <Dialog.Frame {...rest} variant={variant}>
      <Frame<K, E>
        value={value}
        onChange={onChange}
        data={data}
        getItem={getItem}
        subscribe={subscribe}
        allowNone={allowNone}
        onFetchMore={onFetchMore}
        itemHeight={itemHeight}
        virtual={virtual}
        selectedFirst
        closeDialogOnSelect={closeDialogOnSelect}
        onReselect={onReselect}
        autoSelectOnNone={autoSelectOnNone}
        initialHover={initialHover}
        searchVariant={searchVariant}
        keysActive={keysActive}
        cursor={cursor}
        moveX={moveX}
        pinned={pinned}
        overscan={overscan}
      >
        <SingleTrigger
          haulType={haulType}
          icon={icon}
          clearable={allowNone}
          placeholder={placeholder}
          aria-label={label}
          disabled={disabled}
          preview={preview}
          {...triggerProps}
        />
        <SelectDialog
          aria-label={dialogLabel(triggerProps?.["aria-label"] ?? label)}
          {...dialogProps}
          menu={menu}
          hasMenu={hasMenu}
          closeOnMenuItem={closeOnMenuItem}
        >
          <Body<K>
            onSearch={onSearch}
            resourceName={resourceName}
            emptyContent={emptyContent}
            status={status}
            actions={actions}
            footer={footer}
            fixedItems={fixedItems}
          >
            {children}
          </Body>
        </SelectDialog>
      </Frame>
    </Dialog.Frame>
  );
};
