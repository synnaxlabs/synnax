# HTTP driver examples

This directory contains example scripts for working with HTTP/REST devices in Synnax.

## Prerequisites

1. **Software**:
   - Synnax server running
   - Synnax driver running
   - For testing: Mock HTTP server (included in `examples/http_sim/server.py`)
2. **Authentication**: Logged in to Synnax CLI (`uv run sy login`)

## Quick start guide

**Important**: All commands in this guide should be run from the `client/py` directory.

Follow these scripts in order:

### 1. Start the mock server (optional)

If you don't have a real HTTP endpoint, start the included mock server:

```bash
uv run python examples/http_sim/server.py
```

This server simulates:

- **GET /health** — Simple health check returning `{"status": "ok"}`
- **GET /api/v1/data** — Sensor data (temperature, pressure, humidity) with sine waves
- **GET /api/v1/device** — Device state including writable fields
- **PUT /api/v1/setpoint** — Accept setpoint values up to 1000, and refuse higher ones
  with a 400
- **POST /api/v1/control** — Accept control commands (power, mode)
- **PATCH /api/v1/config** — Partial config updates

The server runs on `http://127.0.0.1:8081` by default. Use `--https` for TLS and
`--auth <type>` for authentication testing.

### 2. Connect your HTTP server

Register your HTTP server with Synnax:

```bash
uv run python examples/http_sim/connect_server.py
```

This script will:

- Check if the server is already registered
- Register the server with the embedded Synnax rack
- Configure the health check endpoint

**Configuration**: Edit the constants at the top of `connect_server.py`:

- `DEVICE_NAME`: A friendly name for your HTTP server
- `HOST`: The IP address or host name of the server (e.g., `127.0.0.1`)
- `PORT`: The port of the server (`8081` for the mock server)

### 3. Read data from HTTP endpoints

Poll an HTTP endpoint for sensor data:

```bash
uv run python examples/http_sim/read_task.py
```

This example:

- Creates channels for temperature, pressure, and humidity
- Configures a read task polling GET `/api/v1/data` at 1 Hz
- Reads each response as a message of an ICD, with JSON pointers (`/temperature`,
  `/pressure`, `/humidity`) for its fields
- Displays live values
- Press Ctrl+C to stop

### 4. Write commands via HTTP

Send commands to an HTTP endpoint:

```bash
uv run python examples/http_sim/write_task.py
```

This example:

- Creates a command channel for setpoint control
- Configures a write task sending PUT `/api/v1/setpoint`
- Writes setpoint values (20.0, 25.0, ..., 65.0) at 1 Hz for 10 seconds

## Server configuration

### Connection

An HTTP server holds an address and a transport. A plaintext transport uses HTTP, and a
TLS transport uses HTTPS:

```python
from x import net

server = sy.http.server.Server(
    name="HTTP Server",
    rack=rack.key,
    address=net.Address(host="192.168.1.100", port=8080),
    transport=sy.tls.PlaintextTransport(),
    timeout=5 * sy.TimeSpan.SECOND,
)
client.http.servers.create(server)
```

### Authentication

Credentials are secrets. Create the secret, then reference its key:

```python
token = client.secrets.create(name="HTTP token", value="my-token").key
server.auth = sy.http.auth.BearerAuth(token=token)
```

`BasicAuth`, `APIKeyHeaderAuth`, and `APIKeyQueryParamAuth` work the same way.

### Health check

Configure how the Driver monitors the server:

```python
server.health_check = sy.http.server.HealthCheck(
    path="/health",
    response=sy.http.server.StringResponse(pointer="/status", expected_value="ok"),
)
```

## Read task requests

Each read endpoint sends a request message of an ICD and reads the response as a reply
message of the same ICD. The `http` part of the request message holds the method, the
path, and the parameters. The request message names its replies in `replies`. A GET
request has no body, so its payload is a text payload with no fields:

```python
request = sy.icd.Message(
    name="GET /api/v1/data",
    payload=sy.icd.TextPayload(),
    http=sy.icd.HTTPRequest(method="GET", path="/api/v1/data"),
    replies=[data.key],
)
```

### Parameters

A parameter is a header, a query parameter, or a path parameter. The ICD holds its name,
and the endpoint gives its value with a value binding. A parameter with a default sends
the default when the endpoint gives no value. A path parameter fills the `{name}` part
of the path:

```python
unit = sy.icd.HTTPParameter(name="unit", location="path")
scale = sy.icd.HTTPParameter(name="scale", location="query", default="1")
request = sy.icd.Message(
    name="GET /units/{unit}",
    payload=sy.icd.TextPayload(),
    http=sy.icd.HTTPRequest(path="/units/{unit}", parameters=[unit, scale]),
    replies=[data.key],
)
endpoint_request = sy.icd.WriteMessage(
    message=request.key,
    bindings=[
        sy.icd.ValueWriteBinding(
            field=unit.key, value=sy.icd.StringWriteValue(value="7")
        ),
    ],
)
```

## Read task fields

The task reads each response as a reply message. Each field of the message names a value
in the response, and the task binds each field to a channel.

### JSON pointers

Fields use [JSON Pointer](https://datatracker.ietf.org/doc/html/rfc6901) syntax to
extract values from the response body:

```python
temperature = sy.icd.FloatJSONField(name="temperature", pointer="/temperature")
sensor = sy.icd.FloatJSONField(name="sensor_0", pointer="/sensors/sensor_0")
data = sy.icd.Message(
    name="GET /api/v1/data response",
    payload=sy.icd.JSONPayload(fields=[temperature, sensor]),
)
request = sy.icd.Message(
    name="GET /api/v1/data",
    payload=sy.icd.TextPayload(),
    http=sy.icd.HTTPRequest(path="/api/v1/data"),
    replies=[data.key],
)
server = client.icds.create(name="HTTP Server", messages=[request, data])
endpoint = sy.http.ReadEndpoint(
    icd=server.key,
    request=sy.icd.WriteMessage(message=request.key),
    messages=[
        sy.icd.ReadMessage(
            message=data.key,
            bindings=[
                sy.icd.ReadBinding(field=temperature.key, channel=temp_ch.key),
                sy.icd.ReadBinding(field=sensor.key, channel=sensor_ch.key),
            ],
        )
    ],
)
```

### Timestamp fields

For hardware-timed data, add a timestamp field to the message, and put its key in `time`
on the message. It gives the time of each sample, so it needs no channel:

```python
stamp = sy.icd.TimestampJSONField(
    name="timestamp",
    pointer="/timestamp",
    time_format="unix_sec",  # iso8601, unix_sec, unix_ms, unix_us, unix_ns
)
read = sy.icd.ReadMessage(
    message=data.key,
    time=stamp.key,
    bindings=[
        sy.icd.ReadBinding(field=temperature.key, channel=temp_ch.key),
    ],
)
```

### Fields with words

Link a field to an enumeration, and give the word that the device sends for each entry.
A read writes the value of the entry of each word:

```python
mode = client.enumerations.create(
    name="Mode",
    entries=[
        sy.enumeration.Entry(key="off", value=0, name="Off"),
        sy.enumeration.Entry(key="on", value=1, name="On"),
        sy.enumeration.Entry(key="error", value=2, name="Error"),
    ],
)
status = sy.icd.UnsignedJSONField(
    name="status",
    pointer="/status",
    states=sy.icd.States(
        enumeration=mode.key,
        words=[
            sy.icd.Word(text="OFF", entry="off"),
            sy.icd.Word(text="ON", entry="on"),
            sy.icd.Word(text="ERROR", entry="error"),
        ],
    ),
)
```

## Write task messages

Each write endpoint sends a message of an ICD as the body of its request. The `http`
part of the message holds the method, the path, and the parameters. A binding fills each
field and parameter of the message from a command channel or a fixed value. A field with
no binding sends its default. A parameter takes only a fixed string value.

```python
value = sy.icd.FloatJSONField(name="value", pointer="/value")
source = sy.icd.StringJSONField(name="source", pointer="/source")
message = sy.icd.Message(
    name="PUT /api/v1/setpoint",
    payload=sy.icd.JSONPayload(fields=[value, source]),
    http=sy.icd.HTTPRequest(method="PUT", path="/api/v1/setpoint"),
)
ic = client.icds.create(name="HTTP Server commands", messages=[message])

sy.http.WriteEndpoint(
    icd=ic.key,
    message=sy.icd.WriteMessage(
        message=message.key,
        bindings=[
            sy.icd.ChannelWriteBinding(field=value.key, channel=cmd_ch.key),
            sy.icd.ValueWriteBinding(
                field=source.key, value=sy.icd.StringWriteValue(value="python-client")
            ),
        ],
    ),
)
```

## Troubleshooting

### "Server not found"

- Ensure the HTTP server is running and accessible
- Check network connectivity: `curl http://<HOST>/health`
- Verify the correct host and port

### "Failed to connect server"

- Verify the Synnax driver is running
- Check that the host is correct
- For HTTPS: set `transport=sy.tls.TLSTransport()` and make sure the server certificate
  is valid. To accept any certificate, set
  `server_trust=sy.tls.ValidationDisabledServerTrust()` on the transport.

### "Task configuration failed"

- Ensure the server was connected successfully first
- Verify the paths of the request messages are correct
- Check that JSON Pointers match the response structure
- Ensure channel data types are compatible

### Health check shows the server as unhealthy

- Verify the health check path returns a 2xx status code
- If using response validation, confirm the response matches the expected value
- Check authentication configuration

## Additional resources

- [JSON Pointer Specification (RFC 6901)](https://datatracker.ietf.org/doc/html/rfc6901)
- [Synnax HTTP Driver Documentation](https://docs.synnaxlabs.com/reference/hardware/http/)

## Next steps

After running these examples, you can:

- Create custom read/write tasks in the Synnax Console
- Build real-time dashboards with your HTTP endpoint data
- Integrate HTTP control into automated sequences
- Combine with other drivers (Modbus, OPC UA, etc.) for multi-protocol systems
