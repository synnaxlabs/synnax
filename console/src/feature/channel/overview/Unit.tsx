// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type arc, channel } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc, Channel } from "@synnaxlabs/pluto";
import { unit } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import type { PartProps } from "@/feature/channel/overview/Header";
import { Arc as PlatformArc } from "@/platform/arc";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

const UNKNOWN_NOTE = " Synnax does not know this unit, so it never converts it.";
const FAILED_NOTE =
  " Synnax could not find the automations and calculations that change.";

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
  const { unit: now, units = {}, virtual, origin } = ch;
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
  // The new samples of a copy have the unit of its origin on another Core.
  if (virtual || origin != null)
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

/**
 * @returns the query for the programs that a corrected unit changes, or null for a
 * first unit. Programs from before it go on as they are.
 */
const changesQuery = (
  ch: channel.Channel,
  [{ edit }]: Choice[],
): arc.UnitChangesParams | null =>
  ch.unit === "" || edit.unitLabels == null
    ? null
    : { channel: ch.key, labels: edit.unitLabels };

/** @returns the full name of a unit, so that MA is not taken for mA. */
const spell = ({ symbol, name }: unit.Unit): string =>
  name.toLowerCase() === symbol.toLowerCase() ? "" : `${symbol}: ${name}. `;

interface ChangeProps {
  ch: channel.Channel;
  /** The unit that the user typed. */
  next: string;
  saving: boolean;
  onSave: (edit: Choice["edit"]) => void;
  onCancel: () => void;
}

/** What a typed unit changes, and the buttons that save it. */
const Change = ({ ch, next, saving, onSave, onCancel }: ChangeProps): ReactElement => {
  const { note, choices } = propose(ch, next);
  const known = unit.find(next);
  const query = changesQuery(ch, choices);
  const { data, variant } = Arc.useResultUnitChanges(query);
  const { effects = [], hidden = 0 } = data ?? {};
  return (
    <>
      <Text.Text level="small" color={9} className={CSS.BE("channel-overview", "note")}>
        {known != null && spell(known)}
        {note}
        {known == null && next !== "" && UNKNOWN_NOTE}
        {variant === "error" && FAILED_NOTE}
        {(effects.length > 0 || hidden > 0) &&
          " These automations and calculations change:"}
      </Text.Text>
      {(effects.length > 0 || hidden > 0) && (
        <Flex.Box y gap="medium" className={CSS.BE("channel-overview", "effects")}>
          <PlatformArc.UnitEffects effects={effects} />
          {hidden > 0 && (
            <Text.Text level="small" color={9}>
              {hidden}
              {effects.length > 0 && " more"} that you cannot open
            </Text.Text>
          )}
        </Flex.Box>
      )}
      <Flex.Box x gap="small" className={CSS.BE("channel-overview", "confirm")}>
        <Button.Button variant="outlined" onClick={onCancel}>
          Cancel
        </Button.Button>
        {choices.map(({ label, edit }, i) => (
          <Button.Button
            key={label}
            variant={i === choices.length - 1 ? "filled" : "outlined"}
            disabled={saving || variant === "loading"}
            onClick={() => onSave(edit)}
          >
            {label}
          </Button.Button>
        ))}
      </Flex.Box>
    </>
  );
};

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
  const invalidateChanges = Arc.useInvalidateUnitChanges();
  if (!unit.measures(ch.dataType) || (!canEdit && ch.unit === "")) return null;
  const handleChange = (text: string): void => {
    const typed = unit.normalize(text);
    if (typed === ch.unit) return setDraft(null);
    // The programs can be others than when the user last typed this unit.
    const query = changesQuery(ch, propose(ch, typed).choices);
    if (query != null) invalidateChanges(query);
    setDraft(typed);
  };
  // The cached channel takes the unit before the Core answers.
  const next = draft === ch.unit ? null : draft;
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
        {next != null && (
          <Change
            ch={ch}
            next={next}
            saving={variant === "loading"}
            onSave={(edit) => update({ key: ch.key, ...edit })}
            onCancel={() => setDraft(null)}
          />
        )}
      </div>
    </RecordPage.Field>
  );
};
