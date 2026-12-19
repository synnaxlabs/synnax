// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/can/bus/InterfaceField.css";

import {
  type can,
  DisconnectedError,
  NotFoundError,
  type rack,
  status,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, errors } from "@synnaxlabs/x";
import {
  type KeyboardEvent,
  type MouseEvent,
  type ReactElement,
  useRef,
  useState,
} from "react";

import { formPath } from "@/feature/can/bus/queries";
import { CSS } from "@/platform/css";
import type { Rack } from "@/platform/rack";
import { Suggestions } from "@/platform/suggestions";

export const INTERFACE_PATH = deep.variant(
  formPath.adapter,
  "backend",
  "socketcan",
).interface;

const MAX_SUGGESTIONS = 8;

type Mode = "button" | "focus";

// TODO(SY-8123): remove the switch once a picker is chosen.
const pickerMode = (): Mode => {
  try {
    return localStorage.getItem("synnax-dev-can-picker") === "focus"
      ? "focus"
      : "button";
  } catch {
    return "button";
  }
};

const MODE: Mode = import.meta.env.DEV ? pickerMode() : "button";

type Result =
  | { variant: "loading" }
  | { variant: "success"; interfaces: can.Interface[] }
  | { variant: "note"; status: status.Status };

interface State {
  rack: rack.Key;
  result: Result;
}

const note = (crude: status.Crude): Result => ({
  variant: "note",
  status: status.create(crude),
});

/** Asks the Driver on the rack for the CAN interfaces of its host. */
const list = async (client: Client | null, key: rack.Key): Promise<Result> => {
  if (client == null) throw new DisconnectedError();
  let interfaces: can.Interface[] | null = null;
  try {
    interfaces = await client.can.listInterfaces(key);
  } catch (e) {
    // A Driver from before the scan task has no task to ask.
    if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
  }
  if (interfaces != null && interfaces.length > 0)
    return { variant: "success", interfaces };
  const { name } = await client.racks.retrieve({ key });
  if (interfaces == null)
    return note({
      variant: "warning",
      message: "This Driver cannot list CAN interfaces",
      description: `Update the Driver on ${name}.`,
    });
  return note({
    variant: "info",
    message: "The Driver finds no CAN interfaces",
    description: `Plug the adapter in to ${name}.`,
  });
};

const preview = ({ product, serial }: can.Interface): string =>
  [product, serial == null ? undefined : `SN ${serial}`]
    .filter((p) => p != null)
    .join(" · ");

const nameOf = ({ adapter }: can.Interface): string => adapter.interface;

interface InterfaceInputProps extends Input.Control<string> {
  blocked: Rack.BlockedReason | null;
}

const NO_RACK: Rack.BlockedReason = { message: "Select the Driver to connect from" };

const InterfaceInput = ({
  value,
  onChange,
  blocked: rackBlocked,
}: InterfaceInputProps): ReactElement => {
  const client = Synnax.use();
  const { set } = Form.useContext();
  const rack = Form.useFieldValue(formPath.rack);
  const blocked = rackBlocked ?? (rack === 0 ? NO_RACK : null);
  const [state, setState] = useState<State | null>(null);
  const [open, setOpen] = useState(false);
  // The text typed since the list opened. The list shows every interface until then.
  const [typed, setTyped] = useState<string | null>(null);
  const [active, setActive] = useState(-1);
  const ref = useRef<HTMLInputElement>(null);
  const current = state?.rack === rack ? state.result : null;
  const found = current?.variant === "success" ? current.interfaces : [];
  const prefix = typed?.toLowerCase() ?? "";
  const suggestions = found
    .filter((i) => nameOf(i).toLowerCase().startsWith(prefix))
    .slice(0, MAX_SUGGESTIONS);
  const fetch = async () => {
    setState({ rack, result: { variant: "loading" } });
    let result: Result;
    try {
      result = await list(client, rack);
    } catch (e) {
      result = {
        variant: "note",
        status: status.fromException(e, "Failed to list CAN interfaces"),
      };
    }
    setState({ rack, result });
  };
  const show = (): void => {
    if (blocked != null) return;
    setOpen(true);
    setTyped(null);
    setActive(-1);
    void fetch();
  };
  const close = (): void => {
    setOpen(false);
    setActive(-1);
  };
  const choose = (i: can.Interface): void => {
    set(formPath.adapter, i.adapter);
    close();
  };
  const handleChange = (text: string): void => {
    onChange(text);
    setActive(-1);
    if (open) setTyped(text);
    else if (MODE === "focus" && blocked == null) {
      setOpen(true);
      setTyped(text);
      if (current == null) void fetch();
    }
  };
  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>): void => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (!open) return show();
      const { key } = e;
      setActive((a) => Suggestions.move(a, suggestions.length, key));
    } else if (e.key === "Enter" && open && suggestions[active] != null) {
      e.preventDefault();
      e.stopPropagation();
      choose(suggestions[active]);
    } else if (e.key === "Escape" && open) {
      // The list closes first, so the dialog stays open.
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  };
  const loading = current?.variant === "loading";
  let noteStatus: status.Status | null = null;
  if (current?.variant === "loading")
    noteStatus = status.create({
      variant: "loading",
      message: "Listing the CAN interfaces of the Driver",
    });
  else if (current?.variant === "note") noteStatus = current.status;
  const visible = open && (noteStatus != null || suggestions.length > 0);
  return (
    <div className={CSS.B("can-interface")}>
      <Input.Text
        ref={ref}
        value={value}
        onChange={handleChange}
        placeholder="can0"
        spellCheck={false}
        grow
        onFocus={MODE === "focus" ? show : undefined}
        onBlur={close}
        onKeyDown={handleKeyDown}
      >
        {MODE === "button" && (
          <Button.Button
            variant="outlined"
            tooltip={blocked?.message ?? "Find interfaces"}
            aria-label="Find interfaces"
            disabled={blocked != null}
            status={loading ? "loading" : undefined}
            onMouseDown={(e: MouseEvent) => e.preventDefault()}
            onClick={() => {
              ref.current?.focus();
              show();
            }}
          >
            <Icon.Search />
          </Button.Button>
        )}
      </Input.Text>
      {visible && (
        <Suggestions.List aria-label="CAN interfaces">
          {noteStatus != null && (
            <div className={CSS.BE("can-interface", "note")}>
              <Status.Summary status={noteStatus} level="small" center={false} />
            </div>
          )}
          {suggestions.map((i, index) => (
            <Suggestions.Option
              key={nameOf(i)}
              active={index === active}
              onChoose={() => choose(i)}
            >
              <Text.Text el="span">{nameOf(i)}</Text.Text>
              <Text.Text el="span" level="small" color={9} overflow="fade">
                {preview(i)}
              </Text.Text>
            </Suggestions.Option>
          ))}
        </Suggestions.List>
      )}
    </div>
  );
};

export interface InterfaceFieldProps {
  /** Why no Driver can list interfaces now, or null when the rack of the form can. */
  blocked: Rack.BlockedReason | null;
}

/**
 * The interface of a SocketCAN adapter. The person types the name, or picks one of the
 * interfaces that the Driver of the form's rack finds.
 */
export const InterfaceField = ({ blocked }: InterfaceFieldProps): ReactElement => (
  <Form.Field<string>
    path={INTERFACE_PATH}
    label="Interface"
    padHelpText={false}
    emptiable
    required
  >
    {(p) => <InterfaceInput {...p} blocked={blocked} />}
  </Form.Field>
);
