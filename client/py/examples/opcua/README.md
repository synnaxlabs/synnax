# OPC UA examples

This directory contains example scripts for working with OPC UA servers in Synnax.

## Prerequisites

1. **Hardware/Software**: An OPC UA server accessible over the network
2. **Software**:
   - Synnax server running
   - Synnax driver running
   - For testing: OPC UA test server (included in `examples/opcua/server.py`)
3. **Authentication**: Logged in to Synnax CLI (`uv run sy login`)

## Quick start guide

**Important**: All commands in this guide should be run from the `client/py` directory.

Follow these scripts in order:

### 1. Start the test server (optional)

If you don't have a real OPC UA server, start the included test server:

```bash
uv run python -m examples.opcua.server
```

To start a TLS-encrypted server (Basic256Sha256, port 4842):

```bash
uv run python -m examples.opcua.server --tls
```

To start a TLS-encrypted server with username/password authentication (port 4843):

```python
from examples.opcua import OPCUATLSAuthSim
import synnax as sy

sim = OPCUATLSAuthSim(rate=50 * sy.Rate.HZ)
sim.start()
```

This server simulates:

- **Float variables** (my_float_0, my_float_1): Sine wave data
- **Array variables** (my_array_0, my_array_1): Arrays of sine wave values (5 elements
  each)
- **Boolean variables** (my_bool_0, my_bool_1): Square wave patterns
- **Command variables** (command_0, command_1, command_2): Writable float values

The server runs on `opc.tcp://127.0.0.1:4841/` by default (port 4842 with `--tls`, port
4843 for TLS with username/password). On startup, it prints the node IDs of the command
variables.

### 2. Connect from the Console

If you're connecting to the test servers manually from the Synnax Console (Server >
Connect), use these settings:

#### Plain (no encryption)

| Field           | Value                       |
| --------------- | --------------------------- |
| Name            | OPC UA Server               |
| Endpoint        | `opc.tcp://127.0.0.1:4841/` |
| Username        | _(leave blank)_             |
| Password        | _(leave blank)_             |
| Security Mode   | None                        |
| Security Policy | None                        |

#### TLS (encryption only)

| Field           | Value                       |
| --------------- | --------------------------- |
| Name            | OPC UA TLS Server           |
| Endpoint        | `opc.tcp://127.0.0.1:4842/` |
| Username        | _(leave blank)_             |
| Password        | _(leave blank)_             |
| Security Mode   | Sign And Encrypt            |
| Security Policy | Basic 256-bit with SHA-256  |

The server accepts the Driver certificate, so keep **Client certificate** set to
**Driver certificate**. Click **Connect**, check the thumbprint of the certificate the
server sent, and click **Trust**.

#### TLS + username/password

| Field           | Value                       |
| --------------- | --------------------------- |
| Name            | OPC UA TLS Auth Server      |
| Endpoint        | `opc.tcp://127.0.0.1:4843/` |
| Username        | `testuser`                  |
| Password        | `testpass`                  |
| Security Mode   | Sign And Encrypt            |
| Security Policy | Basic 256-bit with SHA-256  |

Connect it the same way as the TLS server above.

### 3. Connect your OPC UA server (script)

Register your OPC UA server with Synnax:

```bash
uv run python examples/opcua/connect_server.py
```

To connect a TLS-encrypted server (Basic256Sha256, port 4842):

```bash
uv run python examples/opcua/connect_server.py --tls
```

To connect a TLS-encrypted server with username/password auth (port 4843):

```bash
uv run python examples/opcua/connect_server.py --tls-auth
```

This script will:

- Check if the server is already registered
- Register the server with the embedded Synnax rack
- Set up the server configuration (including security settings and credentials)

**Configuration**: Edit the constants at the top of `connect_server.py` to match your
server:

- `PLAIN_DEVICE_NAME` / `TLS_DEVICE_NAME` / `TLS_AUTH_DEVICE_NAME`: Friendly names for
  your OPC UA servers
- `PLAIN_ENDPOINT` / `TLS_ENDPOINT` / `TLS_AUTH_ENDPOINT`: OPC UA endpoint URLs
- `TLS_AUTH_USERNAME` / `TLS_AUTH_PASSWORD`: Credentials for username/password auth

### 4. Read float data from OPC UA nodes

Read scalar float values from the server:

```bash
uv run python examples/opcua/read_task.py
uv run python examples/opcua/read_task.py --tls
uv run python examples/opcua/read_task.py --tls-auth
```

This example:

- Creates channels for timestamps and two float variables (my_float_0, my_float_1)
- Configures a read task sampling at 10 Hz, streaming at 10 Hz
- Displays live values from the OPC UA nodes
- Press Ctrl+C to stop

**What you'll see**: Real-time sine wave values from my_float_0 and my_float_1.

**Node IDs**: The example uses node IDs like `NS=2;I=8` to identify OPC UA variables.
`server.py` prints only the IDs of the command variables. Find other IDs with a browser
such as UaExpert.

### 5. Read array data from OPC UA nodes

Read array data in high-performance array mode:

```bash
uv run python examples/opcua/read_task_array.py
uv run python examples/opcua/read_task_array.py --tls
uv run python examples/opcua/read_task_array.py --tls-auth
```

This example:

- Creates channels for two array variables (my_array_0, my_array_1)
- Configures a read task with array sampling, with `ArraySampling(size=5)`
- Each sample contains an entire array of 5 float values
- Displays live array values
- Press Ctrl+C to stop

**What you'll see**: Arrays of 5 sine wave values updated at 10 Hz.

**Array mode**: More efficient for high-rate data when the OPC UA server provides data
in array format with consistent size.

### 6. Read boolean data from OPC UA nodes

Read boolean (digital) values from the server:

```bash
uv run python examples/opcua/read_task_boolean.py
uv run python examples/opcua/read_task_boolean.py --tls
uv run python examples/opcua/read_task_boolean.py --tls-auth
```

This example:

- Creates channels for two boolean variables (my_bool_0, my_bool_1)
- Configures a read task sampling at 10 Hz
- Displays live True/False states
- Press Ctrl+C to stop

**What you'll see**: Boolean values toggling in a square wave pattern.

**Note**: Boolean data is stored as UINT8 in Synnax (0 for False, 1 for True).

### 7. Write commands to OPC UA nodes

Send commands to writable OPC UA nodes:

```bash
uv run python examples/opcua/write_task.py
uv run python examples/opcua/write_task.py --tls
uv run python examples/opcua/write_task.py --tls-auth
```

This example:

- Controls three command variables (command_0, command_1, command_2)
- Writes float values at 1 Hz for 10 seconds
- Tracks command channels

**What you'll see**: Commands sent to the OPC UA server. Check the server terminal to
verify values were received.

**Important**: Update the node IDs in `write_task.py` with the actual values printed by
your server.

### 8. Delete server (cleanup)

When finished, remove the server registration:

```bash
uv run python examples/opcua/delete_server.py
uv run python examples/opcua/delete_server.py --tls
uv run python examples/opcua/delete_server.py --tls-auth
```

This will remove the server and all associated tasks from Synnax.

## OPC UA node identification

### Node IDs

OPC UA uses Node IDs to identify variables. Common formats:

- **Numeric**: `NS=2;I=8` (namespace 2, integer identifier 8)
- **String**: `NS=2;S=MyVariable` (namespace 2, string identifier)
- **GUID**: `NS=2;G=<uuid>` (namespace 2, GUID identifier)
- **Opaque**: `NS=2;B=<base64>` (namespace 2, byte string)

**Important**: Node IDs can change between server restarts. Use browsing/discovery to
find current IDs.

### Node classes

- **Variable**: Data values (most common for I/O)
- **Object**: Organizational structure
- **Method**: Callable functions
- **ObjectType**: Type definitions
- **VariableType**: Variable type definitions

## Channel types

### Read channels

- **ReadChannel**: Generic read channel for any OPC UA variable
  - `channel`: Synnax channel key
  - `node_id`: OPC UA node identifier (e.g., `"NS=2;I=8"`)
  - `data_type`: Synnax data type (e.g., `"float32"`, `"uint16"`, `"boolean"`)
  - Use for any readable OPC UA variable

### Write channels

- **WriteChannel**: Generic write channel for any writable OPC UA variable
  - `cmd_channel`: Synnax command channel key
  - `node_id`: OPC UA node identifier
  - Use for any writable OPC UA variable

## Data types

OPC UA supports many data types. Common mappings to Synnax:

| OPC UA type | Synnax type | Notes                   |
| ----------- | ----------- | ----------------------- |
| Float       | `float32`   | 32-bit floating point   |
| Double      | `float64`   | 64-bit floating point   |
| Int16       | `int16`     | 16-bit signed integer   |
| Int32       | `int32`     | 32-bit signed integer   |
| Int64       | `int64`     | 64-bit signed integer   |
| UInt16      | `uint16`    | 16-bit unsigned integer |
| UInt32      | `uint32`    | 32-bit unsigned integer |
| UInt64      | `uint64`    | 64-bit unsigned integer |
| Boolean     | `uint8`     | Stored as 0 or 1        |
| Byte        | `uint8`     | 8-bit unsigned integer  |

## Array mode vs. unary mode

### Unary mode (default)

- Reads scalar (single) values from OPC UA nodes
- Each sample is one value per channel
- Best for: Individual sensors, setpoints, status values
- Example: `ReadTask(sample_rate=10*sy.Rate.HZ, ...)`

### Array mode

- Reads entire arrays from OPC UA nodes
- Each sample contains multiple values (fixed array size)
- Best for: High-speed data acquisition, waveforms, batched readings
- Example:
  `ReadTask(sample_rate=10*sy.Rate.HZ, sampling=sy.opcua.ArraySampling(size=5), ...)`

**Performance**: Array mode is more efficient for high-rate data when the server
provides arrays.

## Security

OPC UA supports various security policies:

- **None**: No encryption (insecure, for testing only)
- **Basic128Rsa15**: Deprecated, avoid using
- **Basic256**: Moderate security
- **Basic256Sha256**: Recommended for most applications
- **Aes128-Sha256-RsaOaep**: High security
- **Aes256-Sha256-RsaPss**: Highest security

### TLS test server

The included test server supports TLS encryption via the `OPCUATLSSim` class, which runs
on port 4842 with `Basic256Sha256_SignAndEncrypt`. Self-signed certificates for both
server and client are generated automatically under `examples/opcua/certificates/`.

```python
from examples.opcua import OPCUATLSSim

sim = OPCUATLSSim()
sim.start()  # Starts TLS server on opc.tcp://127.0.0.1:4842/
sim.stop()
```

### TLS test server with username/password

The `OPCUATLSAuthSim` class adds username/password authentication on top of TLS
encryption. It runs on port 4843 with `Basic256Sha256_SignAndEncrypt` and requires
credentials (`testuser` / `testpass`).

```python
from examples.opcua import OPCUATLSAuthSim

sim = OPCUATLSAuthSim()
sim.start()  # Starts on opc.tcp://127.0.0.1:4843/
sim.stop()
```

All four server variants expose the same full set of variables (floats, bools, arrays,
commands, timestamps).

**Note**: The default `OPCUASim` uses no encryption for simplicity. For production
deployments, configure security mode, policy, and credentials when registering the
device.

## Sample rates

- **Typical rates**: 1-100 Hz for most OPC UA servers
- **Fast servers**: Up to 1 kHz for high-performance servers
- **Slow servers**: 0.1-1 Hz for slow-updating values

**Stream Rate**: Can match sample rate or be lower. For example, 10 Hz sampling with 10
Hz streaming sends every sample immediately.

**Subscription vs. Polling**: OPC UA typically uses subscriptions with server-side
sampling, which is more efficient than polling.

## Troubleshooting

### "Device not found"

- Ensure the OPC UA server is running
- Check network connectivity: `ping <hostname>`
- Verify the endpoint URL is correct
- Check that the server is listening on the correct port

### "Failed to connect device"

- Verify the Synnax driver is running
- Check the endpoint URL format: `opc.tcp://hostname:port/path`
- Ensure no firewall is blocking the OPC UA port (default: 4840 or 4841)
- Verify security policy compatibility

### "Task configuration failed"

- Ensure the server was connected successfully first
- Verify node IDs are correct (check server startup output)
- Check that data types match the node's actual type
- Ensure sample rates are within server limits

### Node IDs are invalid

- Node IDs can change between server restarts
- Run the server and check its startup output for current node IDs
- Use browsing tools (e.g., UAExpert, UaExplorer) to find node IDs
- Consider using string-based node IDs if available (more stable)

### Array reads fail

- Verify the node actually contains an array
- Check the array sampling `size` matches the server's array length
- Ensure the node's data type supports arrays
- Some servers require specific subscription settings for arrays

### Write commands not working

- Verify the node is writable (check AccessLevel attribute)
- Ensure the command channel data type matches the node type
- Check server logs for write errors
- Verify security settings allow writes

### Connection timeouts

- Reduce sample rate (try 1 Hz first)
- Check network latency: `ping <hostname>`
- Verify the server can handle the requested subscription rate
- Some servers have connection limits - check concurrent sessions

## Additional resources

- [OPC Foundation](https://opcfoundation.org/)
- [OPC UA Specification](https://reference.opcfoundation.org/)
- [Synnax OPC UA Driver Documentation](https://docs.synnaxlabs.com/reference/hardware/opc-ua/)
- [open62541 Documentation](https://www.open62541.org/)

## Next steps

After running these examples, you can:

- Create custom tasks in the Synnax Console
- Build real-time dashboards with your OPC UA data
- Integrate OPC UA control into automated sequences
- Export data for analysis in Python, MATLAB, or other tools
- Browse your OPC UA server's full namespace to discover more variables
