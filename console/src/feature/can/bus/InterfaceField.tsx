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

import {
  BACKEND_NAMES,
  describeInterface,
  nameAdapter,
} from "@/feature/can/bus/adapter";
import { EMPTY_ADAPTERS, formPath } from "@/feature/can/bus/queries";
import { CSS } from "@/platform/css";
import type { Rack } from "@/platform/rack";
import { Suggestions } from "@/platform/suggestions";

export const INTERFACE_PATH = deep.variant(
  formPath.adapter,
  "backend",
  "socketcan",
).interface;

/** The field of each adapter that tells whether it has an interface. */
const REQUIRED_PATHS = {
  socketcan: INTERFACE_PATH,
  kvaser: deep.variant(formPath.adapter, "backend", "kvaser").ean,
  gs_usb: deep.variant(formPath.adapter, "backend", "gs_usb").serial,
} as const satisfies Record<can.bus.Backend, unknown>;

type Result =
  | { variant: "loading" }
  | ({ variant: "success" } & can.Listing)
  | { variant: "note"; status: status.Status };

interface State {
  rack: rack.Key;
  result: Result;
  /** The last interfaces found. They name the picked one during a request. */
  known: can.Interface[];
}

const note = (crude: status.Crude): Result => ({
  variant: "note",
  status: status.create(crude),
});

/** Asks the Driver on the rack for the CAN interfaces of its host. */
const list = async (client: Client | null, key: rack.Key): Promise<Result> => {
  if (client == null) throw new DisconnectedError();
  let listing: can.Listing | null = null;
  try {
    listing = await client.can.listInterfaces(key);
  } catch (e) {
    // The Driver makes its scan task when it starts. A Driver that failed to, or that
    // is older than the task, has none to ask.
    if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
  }
  if (listing != null && listing.interfaces.length + listing.failures.length > 0)
    return { variant: "success", ...listing };
  const { name } = await client.racks.retrieve({ key });
  if (listing == null)
    return note({
      variant: "warning",
      message: "This Driver cannot list CAN interfaces",
      description: `Restart the Driver on ${name}. If that does not help, update it.`,
    });
  return note({
    variant: "info",
    message: "The Driver found no CAN interfaces",
    description: `Check that the CAN adapter is plugged in to ${name} and its driver is installed.`,
  });
};

type Note = Pick<status.Status, "variant" | "message" | "description">;

/**
 * The notes to show with a result. A failure matters to the person only when they want
 * its backend, or when the Driver found no interface at all.
 */
const notesOf = (result: Result | null, backend: can.bus.Backend): Note[] => {
  if (result?.variant === "note") return [result.status];
  if (result?.variant !== "success") return [];
  const { interfaces, failures } = result;
  return failures
    .filter((f) => interfaces.length === 0 || f.backend === backend)
    .map((f) => ({
      variant: "warning",
      message: `Failed to list all ${BACKEND_NAMES[f.backend]} interfaces`,
      description: f.message,
    }));
};

/** Names the adapter of the form as the list of interfaces does, once it is known. */
const labelOf = (adapter: can.bus.Adapter, known: can.Interface[]): string => {
  if (deep.equal(adapter, EMPTY_ADAPTERS[adapter.backend])) return "";
  const match = known.find((i) => deep.equal(i.adapter, adapter));
  return match == null ? nameAdapter(adapter) : describeInterface(match, known).label;
};

interface InterfaceInputProps extends Input.Control<string> {
  adapter: can.bus.Adapter;
  blocked: Rack.BlockedReason | null;
}

const NO_RACK: Rack.BlockedReason = { message: "Select the Driver to connect from" };

const InterfaceInput = ({
  value,
  onChange,
  adapter,
  blocked: rackBlocked,
}: InterfaceInputProps): ReactElement => {
  const client = Synnax.use();
  const { set } = Form.useContext();
  const rack = Form.useFieldValue(formPath.rack);
  // A person cannot type the identity of a vendor's adapter, only pick it.
  const picks = adapter.backend !== "socketcan";
  const blocked = rackBlocked ?? (rack === 0 ? NO_RACK : null);
  const [state, setState] = useState<State | null>(null);
  const [open, setOpen] = useState(false);
  // The text typed since the list opened. The list shows every interface until then.
  const [typed, setTyped] = useState<string | null>(null);
  const [active, setActive] = useState(-1);
  const ref = useRef<HTMLInputElement>(null);
  const known = state?.known ?? [];
  const current = state?.rack === rack ? state.result : null;
  const found = current?.variant === "success" ? current.interfaces : [];
  const prefix = typed?.toLowerCase() ?? "";
  const suggestions = found
    .map((i) => ({ ...describeInterface(i, found), adapter: i.adapter }))
    .filter(({ name }) => name.toLowerCase().startsWith(prefix));
  const request = async (): Promise<void> => {
    const pending: State = { rack, result: { variant: "loading" }, known };
    setState(pending);
    let result: Result;
    try {
      result = await list(client, rack);
    } catch (e) {
      result = {
        variant: "note",
        status: status.fromException(e, "Failed to list CAN interfaces"),
      };
    }
    const next: State = {
      rack,
      result,
      known: result.variant === "success" ? result.interfaces : known,
    };
    // A newer request, such as one to another Driver, keeps its own result.
    setState((s) => (s === pending ? next : s));
  };
  const show = (): void => {
    if (blocked != null) return;
    setOpen(true);
    setTyped(null);
    setActive(-1);
    void request();
  };
  const close = (): void => {
    setOpen(false);
    setActive(-1);
  };
  const choose = (chosen: can.bus.Adapter): void => {
    set(formPath.adapter, chosen);
    close();
  };
  const handleChange = (text: string): void => {
    onChange(text);
    setActive(-1);
    if (open) setTyped(text);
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
      choose(suggestions[active].adapter);
    } else if (e.key === "Escape" && open) {
      // The list closes first, so the dialog stays open.
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  };
  const notes = notesOf(current, adapter.backend);
  const visible = open && notes.length + suggestions.length > 0;
  return (
    <div className={CSS.B("can-interface")}>
      <Input.Text
        ref={ref}
        value={picks ? labelOf(adapter, known) : value}
        onChange={handleChange}
        placeholder={picks ? "Select interface" : "can0"}
        readOnly={picks}
        disabled={picks && blocked != null}
        spellCheck={false}
        grow
        onClick={() => {
          if (picks && !open) show();
        }}
        onBlur={close}
        onKeyDown={handleKeyDown}
      >
        <Button.Button
          variant="outlined"
          tooltip={blocked?.message ?? "Find interfaces"}
          aria-label="Find interfaces"
          disabled={blocked != null}
          status={current?.variant === "loading" ? "loading" : undefined}
          onMouseDown={(e: MouseEvent) => e.preventDefault()}
          onClick={() => {
            ref.current?.focus();
            show();
          }}
        >
          <Icon.Search />
        </Button.Button>
      </Input.Text>
      {visible && (
        <Suggestions.List
          aria-label="CAN interfaces"
          className={CSS.BE("can-interface", "list")}
        >
          {/* Two adapters can have the same text or serial number, so only the index is
              unique. */}
          {notes.map(({ variant, message, description }, i) => (
            <div key={i} className={CSS.BE("can-interface", "note")}>
              <Status.Summary
                variant={variant}
                message={message}
                description={description}
                level="small"
                center={false}
              />
            </div>
          ))}
          {suggestions.map(({ adapter, name, detail }, index) => (
            <Suggestions.Option
              key={index}
              active={index === active}
              onChoose={() => choose(adapter)}
            >
              <Text.Text el="span">{name}</Text.Text>
              {detail !== "" && (
                <Text.Text el="span" level="small" color={9} overflow="fade">
                  {detail}
                </Text.Text>
              )}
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
 * The interface of the adapter. The person types the name of a SocketCAN interface, or
 * picks one of the interfaces that the Driver of the form's rack finds. An interface of
 * a vendor's adapter can only be picked.
 */
export const InterfaceField = ({ blocked }: InterfaceFieldProps): ReactElement => {
  const adapter = Form.useFieldValue(formPath.adapter);
  return (
    <Form.Field<string>
      path={REQUIRED_PATHS[adapter.backend]}
      label="Interface"
      padHelpText={false}
      emptiable
      required
    >
      {(p) => <InterfaceInput {...p} adapter={adapter} blocked={blocked} />}
    </Form.Field>
  );
};
