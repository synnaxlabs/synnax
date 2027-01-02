// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/enumeration/Edit.css";

import { enumeration, icd, type resource, schematic, table } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Entries } from "@/enumeration/Entries";
import { useRename, useResult } from "@/enumeration/queries";
import { Resource } from "@/resource";

// The types whose uses of an enumeration the note counts.
const USE_TYPES = [
  { type: schematic.TYPE_RESOURCE_ID.type, name: "schematic" },
  { type: table.TYPE_RESOURCE_ID.type, name: "table" },
  { type: icd.TYPE_RESOURCE_ID.type, name: "ICD" },
];

const note = (uses: resource.ID[]): string => {
  const counts = USE_TYPES.map(({ type, name }) => ({
    name,
    count: uses.filter((use) => use.type === type).length,
  })).filter(({ count }) => count > 0);
  if (counts.reduce((total, { count }) => total + count, 0) < 2)
    return "Changes every use of this enumeration.";
  const places = counts.map(({ name, count }) => strings.count(count, name));
  return `Changes every use of this enumeration, in ${strings.naturalLanguageJoin(places)}.`;
};

interface EditViewProps {
  itemKey: enumeration.Key;
}

const EditView = ({ itemKey }: EditViewProps): ReactElement => {
  const { data } = useResult({ key: itemKey, includeUses: true });
  const { update: rename } = useRename();
  return (
    <>
      <Text.Text level="small" color={9} className={CSS.BE("enumeration-edit", "note")}>
        {note(data?.uses ?? [])}
      </Text.Text>
      <Input.Text
        value={data?.name ?? ""}
        onChange={(name) => {
          const trimmed = name.trim();
          if (trimmed !== "") rename({ key: itemKey, name: trimmed });
        }}
        onlyChangeOnBlur
        placeholder="Name"
        aria-label="Enumeration name"
        size="small"
        className={CSS.BE("enumeration-edit", "name")}
      />
      <Entries enumeration={itemKey} />
    </>
  );
};

/** The context menu of an option in an enumeration select. Edits save at once. */
export const { OptionMenu, useHasOptionMenu } = Resource.createOptionMenu({
  title: "Edit enumeration",
  EditView,
  resourceID: enumeration.resourceID,
});
