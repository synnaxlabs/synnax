// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { UnexpectedError, type view } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { type Flux, View as PView } from "@synnaxlabs/pluto";
import { deep, type record } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { FormContext, useContext, useSearchContext } from "@/platform/view/context";

/** The filter of the views of resource type T. */
type WhereOf<T extends view.Type> = Extract<view.View, { type: T }>["where"];

export interface FormProps<
  K extends record.Key,
  E extends record.Keyed<K>,
  T extends view.Type,
>
  extends
    PropsWithChildren,
    Pick<
      Flux.UseListReturn<K, E>,
      "data" | "getItem" | "subscribe" | "answered" | "more" | "search"
    > {
  /** The resource type of the enclosing frame. */
  type: T;
  /** Called with the filter that the chips show each time it changes. */
  onWhereChange: (where: WhereOf<T> | undefined) => void;
  /** Whether the user can select an item. Without it, every item can be selected. */
  isSelectable?: (key: K) => boolean;
  /** The height of each item in pixels. The list renders only the items in view. */
  itemHeight: number;
}

/**
 * @throws {UnexpectedError} if type is not the resource type of the enclosing frame.
 */
export const Form = <
  K extends record.Key,
  E extends record.Keyed<K>,
  T extends view.Type,
>({
  children,
  type,
  data,
  getItem,
  subscribe,
  answered,
  more,
  search,
  onWhereChange,
  isSelectable,
  itemHeight,
}: FormProps<K, E, T>): ReactElement | null => {
  const { staticViews, getInitialView, resourceType, selected } =
    useContext("View.Form");
  if (resourceType !== type)
    throw new UnexpectedError(
      `A ${type} form cannot show the views of a ${resourceType} frame`,
    );
  const { term } = useSearchContext("View.Form");
  // The list of a new view starts with no term.
  const searchedRef = useRef("");
  useEffect(() => {
    if (term === searchedRef.current) return;
    searchedRef.current = term;
    search(term);
  }, [term]);
  const isStatic = staticViews.includes(selected);
  const initialView = getInitialView();
  const { form } = PView.useForm({
    query: isStatic ? null : { key: selected },
    initialValues: initialView,
    // A static view is not stored.
    autoSave: !isStatic,
  });
  // The chips show the filter of the form, so the list reads it from the form too. The
  // two agree while a save waits, and when the Core refuses it.
  const where = PForm.useFieldValue<view.View["where"]>(PView.formPath.where, {
    ctx: form,
    optional: true,
  });
  const appliedRef = useRef(initialView.where);
  useEffect(() => {
    const next = where ?? undefined;
    if (deep.equal(appliedRef.current, next)) return;
    appliedRef.current = next;
    // A frame shows only the views of its resource type, which is type.
    onWhereChange(next as WhereOf<T> | undefined);
  }, [where]);
  const [selectedItems, setSelectedItems] = useState<K[]>([]);
  const handleSelect = (keys: K[]): void =>
    setSelectedItems(isSelectable == null ? keys : keys.filter(isSelectable));
  // Several deletes can arrive before a render, so each reads the newest selection.
  const deselect = (key: record.Key): void =>
    setSelectedItems((prev) =>
      prev.some((k) => k === key) ? prev.filter((k) => k !== key) : prev,
    );
  const contextValue = { answered, deselect };
  return (
    <PForm.Form<typeof PView.formSchema> {...form}>
      <Select.Frame
        multiple
        data={data}
        getItem={getItem}
        subscribe={subscribe}
        onChange={handleSelect}
        value={selectedItems}
        onFetchMore={more}
        virtual
        itemHeight={itemHeight}
      >
        <FormContext value={contextValue}>{children}</FormContext>
      </Select.Frame>
    </PForm.Form>
  );
};
