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
  const unitLabels = channel.findUnits(units, now).map((key) => ({ key, unit: next }));
  if (next === "")
    return {
      note: `This removes a wrong unit. Samples in ${now} will have no unit, and their numbers stay the same.`,
      choices: [{ label: "Remove unit", edit: { unitLabels } }],
    };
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

/** @returns the full name of a unit, so that MA is not taken for mA. */
const spell = ({ symbol, name }: unit.Unit): string =>
  name.toLowerCase() === symbol.toLowerCase() ? "" : `${symbol}: ${name}. `;

/** @returns whether a channel of the data type holds numbers, which can have a unit. */
const holdsNumbers = (dataType: DataType): boolean =>
  dataType.isNumeric &&
  !dataType.equals(DataType.TIMESTAMP) &&
  !dataType.equals(DataType.BOOLEAN);

/** The unit of the numbers in the channel, which a person sets or corrects. */
export const Unit = ({ ch, canEdit }: PartProps): ReactElement | null => {
  const [draft, setDraft] = useState<string | null>(null);
  // A failed change keeps the text, so the user can try again. Text typed while the
  // last change saves stays too.
  const { update, variant } = Channel.useEdit({
    afterSuccess: ({ data }) => {
      const saved = data.unit ?? data.unitLabels?.[0]?.unit;
      setDraft((prev) => (prev === saved ? null : prev));
    },
  });
  if (!holdsNumbers(ch.dataType) || (!canEdit && ch.unit === "")) return null;
  const handleChange = (text: string): void => {
    const typed = unit.find(text)?.symbol ?? text.trim();
    setDraft(typed === ch.unit ? null : typed);
  };
  // The cached channel takes the unit before the Core answers.
  const next = draft === ch.unit ? null : draft;
  const proposal = next == null ? null : propose(ch, next);
  const known = next == null ? undefined : unit.find(next);
  return (
    <RecordPage.Field name={<RecordPage.FieldName>Unit</RecordPage.FieldName>}>
      <div className={CSS.BE("record-page", "field-value")}>
        <Input.Text
          value={next ?? ch.unit}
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
              {known != null && spell(known)}
              {proposal.note}
              {known == null && next !== "" && UNKNOWN_NOTE}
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
