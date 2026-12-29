// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel } from "@synnaxlabs/pluto";
import { DataType, unit } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import type { PartProps } from "@/feature/channel/overview/Header";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

const UNKNOWN_NOTE = " Synnax does not know this unit, so it never converts it.";

interface Choice {
  label: string;
  edit: Pick<Channel.EditParams, "unit" | "unitLabels">;
}

interface Proposal {
  note: string;
  /** The ways to save the unit. The last one is the usual one. */
  choices: Choice[];
}

/** @returns what a new unit of the channel changes, and the ways to save it. */
const propose = (ch: channel.Channel, next: string): Proposal => {
  const { unit: now, units = {}, virtual } = ch;
  if (next === "")
    return {
      note: virtual
        ? "New samples will have no unit."
        : `New samples will have no unit. Stored samples stay in ${now}.`,
      choices: [{ label: "Remove unit", edit: { unit: "" } }],
    };
  const unitLabels = channel.findUnits(units, now).map((key) => ({ key, unit: next }));
  if (now !== "")
    return {
      note: `This corrects a wrong unit. Samples in ${now} become ${next}, and their numbers stay the same.`,
      choices: [{ label: "Correct unit", edit: { unitLabels } }],
    };
  if (virtual)
    return {
      note: "The numbers stay the same.",
      choices: [{ label: "Set unit", edit: { unitLabels } }],
    };
  const hadUnit = Object.values(units).some((text) => text !== "");
  const stored = hadUnit ? "stored samples with no unit" : "stored samples";
  return {
    note: `The numbers stay the same. Are the ${stored} in ${next} too?`,
    choices: [
      { label: "Only new samples", edit: { unit: next } },
      { label: "Stored samples too", edit: { unitLabels } },
    ],
  };
};

/** @returns whether a channel of the data type holds numbers, which can have a unit. */
export const holdsNumbers = (dataType: DataType): boolean =>
  dataType.isNumeric &&
  !dataType.equals(DataType.TIMESTAMP) &&
  !dataType.equals(DataType.BOOLEAN);

/** The unit of the numbers in the channel, which a person sets or corrects. */
export const Unit = ({ ch, canEdit }: PartProps): ReactElement | null => {
  const [draft, setDraft] = useState<string | null>(null);
  // A failed change keeps the text, so the user can try again.
  const { update, variant } = Channel.useEdit({ afterSuccess: () => setDraft(null) });
  if (!holdsNumbers(ch.dataType) || (!canEdit && ch.unit === "")) return null;
  const handleChange = (text: string): void => {
    const next = unit.find(text)?.symbol ?? text.trim();
    setDraft(next === ch.unit ? null : next);
  };
  const proposal = draft == null ? null : propose(ch, draft);
  const unknown = draft != null && draft !== "" && unit.find(draft) == null;
  return (
    <RecordPage.Field name={<RecordPage.FieldName>Unit</RecordPage.FieldName>}>
      <div className={CSS.BE("record-page", "field-value")}>
        <Input.Text
          value={draft ?? ch.unit}
          onChange={handleChange}
          onlyChangeOnBlur
          variant="shadow"
          placeholder="None"
          disabled={!canEdit}
          aria-label="Unit"
          className={CSS.BE("channel-overview", "unit")}
        />
        {proposal != null && (
          <>
            <Text.Text
              level="small"
              color={9}
              className={CSS.BE("channel-overview", "note")}
            >
              {proposal.note}
              {unknown && UNKNOWN_NOTE}
            </Text.Text>
            <Flex.Box x gap="small" className={CSS.BE("channel-overview", "confirm")}>
              <Button.Button variant="outlined" onClick={() => setDraft(null)}>
                Cancel
              </Button.Button>
              {proposal.choices.map(({ label, edit }, i) => (
                <Button.Button
                  key={label}
                  variant={i === proposal.choices.length - 1 ? "filled" : "outlined"}
                  disabled={variant === "loading"}
                  onClick={() => update({ key: ch.key, ...edit })}
                >
                  {label}
                </Button.Button>
              ))}
            </Flex.Box>
          </>
        )}
      </div>
    </RecordPage.Field>
  );
};
