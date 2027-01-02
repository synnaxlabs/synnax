#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# On Python 3.15 and later, the submodules below load when a sub-client first uses
# them, not when synnax loads. Older versions ignore this list.
__lazy_modules__ = ["synnax"]

import os
import ssl
import threading
import weakref
from collections.abc import Callable
from typing import Any, Self, overload, override

from urllib3.exceptions import MaxRetryError, SSLError

from alamos import NOOP, Instrumentation
from freighter import URL
from freighter.exceptions import NoTLS, Timeout, Unreachable
from synnax import (
    access as access_,
    arc,
    auth,
    avatar,
    calculation,
    can as can_,
    certificate,
    channel,
    color,
    connection,
    control as control_,
    enumeration,
    ethercat as ethercat_,
    exceptions,
    framer,
    git as git_,
    group,
    http as http_,
    icd,
    imex as imex_,
    impact as impact_,
    kafka as kafka_,
    label,
    labjack as labjack_,
    license as license_,
    lineplot,
    log,
    logix as logix_,
    modbus as modbus_,
    mqtt as mqtt_,
    ni as ni_,
    opcua as opcua_,
    panel,
    project,
    rack,
    ranger,
    resource,
    retention,
    rtsp as rtsp_,
    scale,
    schematic,
    secret,
    serial as serial_,
    sift as sift_,
    signals as signals_,
    status,
    table,
    task,
    tcp as tcp_,
    text,
    tree as tree_,
    udp as udp_,
    user,
    video,
    view,
    websocket as websocket_,
)
from synnax.config import DESKTOP_NOT_RUNNING_MSG, load_options
from synnax.exceptions import ValidationError
from synnax.options import Options
from synnax.telem import CrudeTimeSpan, TimeSpan
from synnax.transport import Transport
from synnax.version import VERSION
from x.exceptions import Registry
from x.params import deprecate_positional


class _Lazy[T]:
    """Builds a sub-client on its first access. The build runs once per client, even
    when threads race for it.
    """

    def __init__(self, build: Callable[["Synnax"], T]) -> None:
        self._build = build
        self._name = build.__name__
        # Keyed by each client's build lock, and weak on the values, so this map never
        # keeps a client or its sub-clients alive.
        self._built: weakref.WeakValueDictionary[object, T] = (
            weakref.WeakValueDictionary()
        )

    @overload
    def __get__(self, obj: None, owner: type) -> Self: ...

    @overload
    def __get__(self, obj: "Synnax", owner: type) -> T: ...

    def __get__(self, obj: "Synnax | None", owner: type) -> "T | Self":
        if obj is None:
            return self
        # After the first build, the value in the instance dict hides this
        # descriptor, so later reads take no lock.
        with obj._build_lock:
            value = self._built.get(obj._build_lock)
            if value is None:
                value = self._build(obj)
                self._built[obj._build_lock] = value
                obj.__dict__[self._name] = value
            return value


def _stop(renewer: auth.APIKeyRenewer, connectivity: connection.Checker) -> None:
    renewer.stop()
    connectivity.stop()


def _connect_failed(e: BaseException | None) -> bool:
    """Reports whether a failure to connect caused e. Only that means Synnax Desktop is
    not running: a read timeout or a reset comes from a Core that is running.
    """
    while e is not None:
        if isinstance(e, MaxRetryError):
            return True
        e = e.__cause__
    return False


def _plaintext_reply(e: BaseException | None) -> bool:
    """Reports whether a TLS handshake that caused e got a reply that is not TLS."""
    while e is not None:
        if isinstance(e, MaxRetryError) and isinstance(e.reason, SSLError):
            return any(
                isinstance(a, ssl.SSLError) and a.reason == "WRONG_VERSION_NUMBER"
                for a in e.reason.args
            )
        e = e.__cause__
    return False


def _set(*names: str) -> bool:
    return any(os.environ.get(n, "").strip() for n in names)


def _no_tls_fix(
    host: str,
    insecure: bool | None,
    secure: bool | None,
    ca_cert: str | None,
    embedded: bool,
) -> str:
    """Names the fix in the source that set the TLS options, in the order that
    load_options reads them.
    """
    if ca_cert or insecure is not None or secure is not None:
        # insecure and secure that disagree raise ValidationError.
        fix = "pass insecure=True" + (
            " in place of secure" if secure is not None else ""
        )
        return fix + (" and remove ca_cert" if ca_cert else "")
    if _set(
        "SYNNAX_CLIENT_INSECURE",
        "SYNNAX_SECURE",
        "SYNNAX_CLIENT_CA_CERT",
        "SYNNAX_CA_CERT",
    ):
        fix = "set SYNNAX_CLIENT_INSECURE=true"
        if _set("SYNNAX_SECURE") and not _set("SYNNAX_CLIENT_INSECURE"):
            fix += " in place of SYNNAX_SECURE"
        # With TLS off, the client ignores SYNNAX_CA_CERT, so only the new name needs
        # unsetting.
        if _set("SYNNAX_CLIENT_CA_CERT"):
            fix += " and unset SYNNAX_CLIENT_CA_CERT"
        return fix
    if not host and not _set("SYNNAX_CLIENT_HOST", "SYNNAX_HOST"):
        # Synnax Desktop runs its Core without TLS and saves that choice in its file.
        if embedded:
            return "restart Synnax Desktop, which saves the options of its Core again"
        return "run `sy login` again with --insecure"
    return "set insecure=True or SYNNAX_CLIENT_INSECURE=true"


class Synnax(framer.Client):
    """Client to perform operations against a Synnax Core.

    If using the Python client for data analysis/personal use, the easiest way to
    connect is to use the `sy login` command, which will prompt and securely store your
    credentials. The client can then be initialized without parameters. When using the
    client in a production environment, it's best to provide the connection parameter as
    arguments loaded from a configuration or environment variable.

    After running the sy login command::
        client = sy.Synnax()

    Without running the sy login command::
        client = sy.Synnax(
            host="synnax.example.com",
            port=9090,
            username="synnax",
            password="your-password",
            ca_cert="/path/to/ca.crt",
        )

    With an API key::
        client = sy.Synnax(host="synnax.example.com", port=9090, api_key="syk_...")

    A client can go to a worker process. The worker gets a new client with the same
    options, which logs in on its first use. The pickled client holds the password or
    API key, so do not save it or send it to another computer.
    """

    connectivity: connection.Checker

    _transport: Transport

    @deprecate_positional(
        "host",
        "port",
        "username",
        "password",
        "secure",
        "open_timeout",
        "read_timeout",
        "keep_alive",
        "max_retries",
        "instrumentation",
        "clock_skew_threshold",
        "ca_cert",
    )
    def __init__(
        self,
        *,
        host: str = "",
        port: int = 0,
        username: str = "",
        password: str = "",
        secure: bool | None = None,
        insecure: bool | None = None,
        open_timeout: CrudeTimeSpan = TimeSpan.SECOND * 5,
        read_timeout: CrudeTimeSpan = TimeSpan.SECOND * 5,
        keep_alive: CrudeTimeSpan = TimeSpan.SECOND * 5,
        keep_alive_timeout: CrudeTimeSpan | None = None,
        max_retries: int = 3,
        instrumentation: Instrumentation = NOOP,
        clock_skew_threshold: TimeSpan = TimeSpan.SECOND,
        ca_cert: str | None = None,
        api_key: str = "",
        save_api_key: Callable[[str], object] | None = None,
        api_key_renew_lead: float = auth.DEFAULT_RENEW_LEAD,
    ):
        """Creates a new client. Each option comes from the argument, then from its
        SYNNAX_CLIENT_* environment variable, then from the default. When neither gives
        a host, the Core that `sy login` saved, or else the Core of Synnax Desktop on
        this computer, comes before the default. The credentials and the TLS options
        (insecure, ca_cert) each come whole from the first source that sets one of them.

        :param host: Hostname of the Core.
        :param port: Port of the Core.
        :param username: Username to authenticate with.
        :param password: Password to authenticate with.
        :param insecure: Whether to connect without TLS, as to a Core that runs with
            --insecure. None means the choice of the next source, and TLS when no
            source sets it. With TLS, the client verifies the Core's certificate against
            only ca_cert, or against the operating system certificate store when
            ca_cert is None.
        :param secure: Deprecated: the inverse of insecure. It stops working in Synnax
            0.64.
        :param open_timeout: The time to wait for a connection. A bare number is
            seconds.
        :param read_timeout: The time to wait for a response. A bare number is seconds.
            An export, a plan, and an apply of a tree have no limit. Neither do an
            export and an import of a project, nor a request that can wait for the Git
            host.
        :param keep_alive: The time between the keep-alives that the Core sends on each
            stream. Zero asks for none, and a nonzero time must be at least one second.
            A bare number is seconds.
        :param keep_alive_timeout: The time after the Core sent its last keep-alive at
            which a stream read raises Unreachable. None is three keep-alive intervals,
            and zero sets no limit. The timeout must cover one message part (1 MiB by
            default), and the data that the link buffers, on the slowest link. A bare
            number is seconds.
        :param max_retries: How many times to retry a request that fails to reach the
            Core, such as the login of a new client. When the connection does not open,
            the client waits one second before each retry. It also limits the retries
            of a request that the Core can have received, when the Core lists the call
            as safe to send again. Zero turns retries off.
        :param clock_skew_threshold: The maximum allowable clock skew between this
            host and Synnax Core before a warning is issued. Defaults to 1 second. A
            slow connection raises it by half the round trip.
        :param api_key: API key to authenticate with, in place of a username and
            password.
        :param save_api_key: Stores a new token of the API key. With it, the client
            renews the key before it expires, for as long as the client is open. It
            runs on a thread of the client, before the client uses the token. When it
            raises, the old token stays in use, and the client tries again. It needs
            the api_key argument, and the next start must read the token that it
            stored. Without it, the client logs a warning before the key expires. Give
            each client its own key, because a renewal ends the use of the old token
            in every other client.
        :param api_key_renew_lead: The part of the key's lifetime that is left when the
            client renews it, or warns: 0.2 renews a key of 30 days 6 days before its
            expiry.
        :param ca_cert: The path to a PEM file of CA certificates that sign the Core's
            certificate, such as the ca.crt that the Core generates.
        """
        if api_key and (username or password):
            raise ValidationError(
                "give either an API key or a username and password, not both"
            )
        if save_api_key is not None and not api_key:
            raise ValidationError(
                "save_api_key needs the api_key argument. The client renews only a key "
                "that the caller loads, not one from sy login, Synnax Desktop, or "
                "SYNNAX_CLIENT_API_KEY."
            )
        opts, embedded = load_options(
            env=os.environ,
            host=host,
            port=port,
            username=username,
            password=password,
            insecure=insecure,
            secure=secure,
            ca_cert=ca_cert,
            api_key=api_key,
        )
        registry = exceptions.create_registry(impact_.EXCEPTION_PROVIDER)
        replayable = connection.Replayable()
        transport = _configure_transport(
            opts=opts,
            open_timeout=open_timeout,
            read_timeout=read_timeout,
            keep_alive=keep_alive,
            keep_alive_timeout=keep_alive_timeout,
            max_retries=max_retries,
            instrumentation=instrumentation,
            registry=registry,
            replayable=replayable.allows,
        )
        auth_client = auth.Client(
            transport=transport.unary,
            proof=(
                auth.APIKeyProof(key=opts.api_key)
                if opts.api_key
                else auth.PasswordProof(username=opts.username, password=opts.password)
            ),
        )
        renewer = auth.APIKeyRenewer(
            auth_client,
            save=save_api_key,
            renew_lead=api_key_renew_lead,
            # The renewer starts after the checker exists.
            clock_skew=lambda: connectivity.state.clock_skew,
        )
        try:
            auth_client.authenticate()
        except Unreachable as e:
            if _plaintext_reply(e):
                raise NoTLS(
                    target=e.target,
                    message=f"The Core at {opts.host}:{opts.port} does not use TLS. "
                    "If it runs with --insecure, "
                    f"{_no_tls_fix(host, insecure, secure, ca_cert, embedded)}.",
                ) from e
            if embedded and _connect_failed(e):
                raise Unreachable(
                    target=e.target, message=DESKTOP_NOT_RUNNING_MSG
                ) from e
            raise
        transport.use(auth_client.middleware())
        transport.use_async(auth_client.async_middleware())
        connectivity = connection.Checker(
            client=transport.unary_no_retry,
            client_version=VERSION,
            clock_skew_threshold=clock_skew_threshold,
            embedded=embedded,
            replayable=replayable,
        )
        renewer.start()
        # Set attributes only from here on. Other threads can read each one at once when
        # an _Unconnected client connects, so each must be ready for use.

        # Not __del__: interpreter finalization would run it after daemon threads
        # are frozen, deadlocking stop()'s join. finalize runs at atexit, before
        # that, and when an unclosed client is garbage collected.
        self._finalizer = weakref.finalize(self, _stop, renewer, connectivity)
        self._arguments: dict[str, Any] = {
            **opts.model_dump(),
            # A worker process can have another working directory.
            "ca_cert": os.path.abspath(opts.ca_cert) if opts.ca_cert else None,
            "open_timeout": open_timeout,
            "read_timeout": read_timeout,
            "keep_alive": keep_alive,
            "keep_alive_timeout": keep_alive_timeout,
            "max_retries": max_retries,
            "clock_skew_threshold": clock_skew_threshold,
            "api_key_renew_lead": api_key_renew_lead,
        }
        self._renews_api_key = save_api_key is not None
        self._registry = registry
        self._transport = transport
        self.auth = auth_client
        self.connectivity = connectivity
        self._build_lock = threading.RLock()
        self._instrumentation = instrumentation
        self._channel_retriever = channel.Retriever(
            client=transport.unary, instrumentation=instrumentation
        )
        super().__init__(
            stream_client=transport.stream,
            async_client=transport.stream_async,
            unary_client=transport.unary,
            file_transport=transport.file_transport,
            retriever=self._channel_retriever,
            deleter=framer.Deleter(
                client=transport.unary, instrumentation=instrumentation
            ),
            registry=registry,
            instrumentation=instrumentation,
        )

    @_Lazy
    def _frames(self) -> framer.Client:
        """The client that sub-clients and records hold in place of this one, so that
        pickling one of them never carries the credentials.
        """
        return framer.Client(
            stream_client=self._stream_client,
            async_client=self._async_client,
            unary_client=self._unary_client,
            file_transport=self._transport.file_transport,
            retriever=self._channels,
            deleter=self._deleter,
            registry=self._registry,
            instrumentation=self.instrumentation,
        )

    @_Lazy
    def channels(self) -> channel.Client:
        return channel.Client(
            client=self._transport.unary,
            frame_client=self._frames,
            retriever=self._channel_retriever,
            creator=channel.Writer(
                client=self._transport.unary, instrumentation=self._instrumentation
            ),
        )

    @_Lazy
    def access(self) -> access_.Client:
        return access_.Client(self._transport.unary, lambda: self.auth.subject)

    @_Lazy
    def users(self) -> user.Client:
        return user.Client(self._transport.unary, self.auth.passwords.change_username)

    @_Lazy
    def avatars(self) -> avatar.Client:
        return avatar.Client(self._transport.unary)

    @_Lazy
    def ranges(self) -> ranger.Client:
        return ranger.Client(
            unary_client=self._transport.unary,
            frame_client=self._frames,
            channel_retriever=self._channel_retriever,
            writer=ranger.Writer(
                client=self._transport.unary,
                no_read_timeout=self._transport.no_read_timeout,
                instrumentation=self._instrumentation,
            ),
            retriever=ranger.Retriever(
                client=self._transport.unary, instrumentation=self._instrumentation
            ),
            signals=self.signals,
            labels=self.labels,
        )

    @_Lazy
    def control(self) -> control_.Client:
        return control_.Client(
            framer=self._frames,
            channels=self._channel_retriever,
            client=self._transport.unary,
        )

    @_Lazy
    def signals(self) -> signals_.Registry:
        return signals_.Registry(
            frame_client=self._frames, channels=self._channel_retriever
        )

    @_Lazy
    def racks(self) -> rack.Client:
        return rack.Client(client=self._transport.unary)

    @_Lazy
    def ethercat(self) -> ethercat_.Client:
        """The clients of the EtherCAT resources in the Core."""
        return ethercat_.Client(client=self._transport.unary)

    @_Lazy
    def git(self) -> git_.Client:
        """The clients of the Git resources in the Core."""
        return git_.Client(
            client=self._transport.unary,
            no_read_timeout=self._transport.no_read_timeout,
        )

    @_Lazy
    def http(self) -> http_.Client:
        """The clients of the HTTP resources in the Core."""
        return http_.Client(client=self._transport.unary)

    @_Lazy
    def kafka(self) -> kafka_.Client:
        """The clients of the Kafka resources in the Core."""
        return kafka_.Client(client=self._transport.unary)

    @_Lazy
    def mqtt(self) -> mqtt_.Client:
        """The clients of the MQTT resources in the Core."""
        return mqtt_.Client(client=self._transport.unary)

    @_Lazy
    def rtsp(self) -> rtsp_.Client:
        """The clients of the RTSP resources in the Core."""
        return rtsp_.Client(client=self._transport.unary)

    @_Lazy
    def ni(self) -> ni_.Client:
        """The clients of the NI resources in the Core."""
        return ni_.Client(
            client=self._transport.unary, channels=self._channel_retriever
        )

    @_Lazy
    def tasks(self) -> task.Client:
        return task.Client(
            client=self._transport.unary,
            frame_client=self._frames,
            rack_client=self.racks,
            channel_retriever=self._channel_retriever,
            status_client=self.statuses,
        )

    @_Lazy
    def resources(self) -> resource.Client:
        return resource.Client(self._transport.unary)

    @_Lazy
    def impact(self) -> impact_.Client:
        return impact_.Client(self._transport.unary, self._transport.file_transport)

    @_Lazy
    def license(self) -> license_.Client:
        return license_.Client(self._transport.unary)

    @_Lazy
    def statuses(self) -> status.Client:
        return status.Client(self._transport.unary)

    @_Lazy
    def arcs(self) -> arc.Client:
        return arc.Client(self._transport.unary, tasks=self.tasks)

    @_Lazy
    def groups(self) -> group.Client:
        return group.Client(self._transport.unary)

    @_Lazy
    def labels(self) -> label.Client:
        return label.Client(self._transport.unary)

    @_Lazy
    def retention_rules(self) -> retention.Client:
        return retention.Client(self._transport.unary)

    @_Lazy
    def colors(self) -> color.Client:
        return color.Client(self._transport.unary)

    @_Lazy
    def enumerations(self) -> enumeration.Client:
        return enumeration.Client(self._transport.unary)

    @_Lazy
    def scales(self) -> scale.Client:
        return scale.Client(self._transport.unary)

    @_Lazy
    def text_styles(self) -> text.Client:
        return text.Client(self._transport.unary)

    @_Lazy
    def calculations(self) -> calculation.Client:
        return calculation.Client(self._transport.unary)

    @_Lazy
    def views(self) -> view.Client:
        return view.Client(client=self._transport.unary)

    @_Lazy
    def secrets(self) -> secret.Client:
        return secret.Client(client=self._transport.unary)

    @_Lazy
    def certificates(self) -> certificate.Client:
        return certificate.Client(client=self._transport.unary)

    @_Lazy
    def labjack(self) -> labjack_.Client:
        return labjack_.Client(
            client=self._transport.unary, channels=self._channel_retriever
        )

    @_Lazy
    def logix(self) -> logix_.Client:
        """The clients of the Allen-Bradley Logix resources in the Core."""
        return logix_.Client(client=self._transport.unary)

    @_Lazy
    def modbus(self) -> modbus_.Client:
        """The clients of the Modbus resources in the Core."""
        return modbus_.Client(client=self._transport.unary)

    @_Lazy
    def opcua(self) -> opcua_.Client:
        """The clients of the OPC UA resources in the Core."""
        return opcua_.Client(client=self._transport.unary, tasks=self.tasks)

    @_Lazy
    def can(self) -> can_.Client:
        """The clients of the CAN resources in the Core."""
        return can_.Client(client=self._transport.unary, tasks=self.tasks)

    @_Lazy
    def serial(self) -> serial_.Client:
        """The clients of the serial resources in the Core."""
        return serial_.Client(client=self._transport.unary, tasks=self.tasks)

    @_Lazy
    def sift(self) -> sift_.Client:
        """The clients of the Sift resources in the Core."""
        return sift_.Client(client=self._transport.unary)

    @_Lazy
    def tcp(self) -> tcp_.Client:
        """The clients of the TCP resources in the Core."""
        return tcp_.Client(client=self._transport.unary)

    @_Lazy
    def udp(self) -> udp_.Client:
        """The clients of the UDP resources in the Core."""
        return udp_.Client(client=self._transport.unary)

    @_Lazy
    def websocket(self) -> websocket_.Client:
        """The clients of the WebSocket resources in the Core."""
        return websocket_.Client(client=self._transport.unary)

    @_Lazy
    def icds(self) -> icd.Client:
        return icd.Client(client=self._transport.unary, registry=self._registry)

    @_Lazy
    def imex(self) -> imex_.Client:
        return imex_.Client(file_transport=self._transport.file_transport)

    @_Lazy
    def projects(self) -> project.Client:
        return project.Client(
            client=self._transport.unary,
            files=self._transport.no_read_timeout,
        )

    @_Lazy
    def tree(self) -> tree_.Client:
        """The files of the records of the Core, as a person keeps them in Git."""
        return tree_.Client(
            client=self._transport.unary,
            files=self._transport.no_read_timeout,
            projects=self.projects,
        )

    @_Lazy
    def tables(self) -> table.Client:
        return table.Client(client=self._transport.unary)

    @_Lazy
    def line_plots(self) -> lineplot.Client:
        return lineplot.Client(
            client=self._transport.unary, channels=self._channel_retriever
        )

    @_Lazy
    def panels(self) -> panel.Client:
        return panel.Client(client=self._transport.unary)

    @_Lazy
    def logs(self) -> log.Client:
        return log.Client(self._transport.unary)

    @_Lazy
    def videos(self) -> video.Client:
        return video.Client(self._transport.unary)

    @_Lazy
    def schematics(self) -> schematic.Client:
        return schematic.Client(
            client=self._transport.unary,
            file_transport=self._transport.file_transport,
        )

    @override
    def __reduce__(self) -> tuple[Any, ...]:
        if type(self) is not Synnax:
            raise TypeError(
                f"cannot pickle {type(self).__name__}: only sy.Synnax itself can go to "
                "another process. Create the client in that process."
            )
        if self._instrumentation is not NOOP:
            raise TypeError(
                "cannot pickle a Synnax client that has an instrumentation argument. "
                "Create the client in the other process."
            )
        if self._renews_api_key:
            raise TypeError(
                "cannot pickle a Synnax client that has a save_api_key argument, "
                "because a renewal of its key would lock out the copy. Create a client "
                "with its own API key in the other process."
            )
        arguments = dict(self._arguments)
        # The proof follows a changed username, a changed password, and a rotated key.
        proof = self.auth.proof
        if isinstance(proof, auth.PasswordProof):
            arguments.update(username=proof.username, password=proof.password)
        elif isinstance(proof, auth.APIKeyProof):
            arguments["api_key"] = proof.key
        return _Unconnected, (arguments,)

    def close(self) -> None:
        """Logs out, shuts down the client, and closes all connections. All open
        iterators or writers must be closed before calling this method. When the Core
        cannot be reached or does not respond in time, the session is left to idle
        out.
        """
        # The threads stop first: a request during the logout would log in again and
        # leave that session open.
        self._finalizer()
        try:
            self.auth.log_out()
        except (Unreachable, Timeout):
            pass


class _Unconnected(Synnax):
    """A client that came from a pickle. It becomes a Synnax on its first use. It does
    not connect while it unpickles, because a multiprocessing.Pool hangs when an
    argument raises there.
    """

    def __init__(self, arguments: dict[str, Any]) -> None:
        self._arguments = arguments
        self._connect_lock = threading.RLock()

    def __getattr__(self, name: str) -> Any:
        # Python looks up special names on its own, such as in copy.
        if name.startswith("__"):
            raise AttributeError(
                f"{type(self).__name__!r} object has no attribute {name!r}"
            )
        with self._connect_lock:
            if type(self) is _Unconnected:
                Synnax.__init__(self, **self._arguments)
                object.__setattr__(self, "__class__", Synnax)
        return getattr(self, name)

    @override
    def __reduce__(self) -> tuple[Any, ...]:
        return _Unconnected, (self._arguments,)

    @override
    def close(self) -> None:
        with self._connect_lock:
            if type(self) is _Unconnected:
                return
        Synnax.close(self)


def _configure_transport(
    *,
    opts: Options,
    open_timeout: CrudeTimeSpan,
    read_timeout: CrudeTimeSpan,
    keep_alive: CrudeTimeSpan,
    keep_alive_timeout: CrudeTimeSpan | None,
    max_retries: int,
    registry: Registry,
    instrumentation: Instrumentation,
    replayable: Callable[[str, dict[str, str] | None], bool],
) -> Transport:
    return Transport(
        instrumentation=instrumentation,
        registry=registry,
        url=URL(host=opts.host, port=opts.port),
        secure=not opts.insecure,
        ca_cert=opts.ca_cert,
        open_timeout=open_timeout,
        read_timeout=read_timeout,
        keep_alive=keep_alive,
        keep_alive_timeout=keep_alive_timeout,
        max_retries=max_retries,
        replayable=replayable,
    )
