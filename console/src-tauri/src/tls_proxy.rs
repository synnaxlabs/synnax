// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! A loopback proxy that opens TLS to a Core for a webview. The webview sends plain
//! HTTP and WebSocket traffic to
//! `http://127.0.0.1:<port>/<secret>/<mode>/<host>/<port>/<path>`, and the proxy sends
//! it to `https://<host>:<port>/<path>` over TLS 1.3. The mode picks the algorithms and
//! the certificates that the proxy trusts:
//!
//! - `cnsa2`: ML-KEM-1024 and AES-256-GCM, which no webview offers.
//! - `default`: the default algorithms of the FIPS module.
//! - `ca=<sha256>`: the default algorithms, for a Core whose CA a person accepted, which
//!   no webview can trust. It names the SHA-256 of that CA.
//!
//! Every process on the machine can reach the listener, so it serves only a request
//! with the secret of this launch and the `Origin` of a Console page. When the proxy
//! cannot reach the Core or the TLS handshake fails, it closes the connection without a
//! response. The webview then reports the same failure as a direct connection.

use std::collections::VecDeque;
use std::ffi::OsStr;
use std::io;
use std::net::{Ipv4Addr, SocketAddr};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use base64::Engine;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use bytes::Bytes;
use http_body_util::combinators::BoxBody;
use http_body_util::{BodyExt, Empty};
use hyper::body::Incoming;
use hyper::client::conn::http1::SendRequest;
use hyper::header::{CONNECTION, HOST, HeaderValue, ORIGIN, UPGRADE};
use hyper::service::service_fn;
use hyper::{Request, Response, StatusCode, Uri};
use hyper_util::rt::TokioIo;
use rustls::ClientConfig;
use rustls::client::danger::ServerCertVerifier;
use rustls::crypto::CryptoProvider;
use rustls::pki_types::pem::{self, PemObject};
use rustls::pki_types::{CertificateDer, ServerName};
use rustls_platform_verifier::Verifier;
use tokio::net::{TcpListener, TcpStream};
use tokio::task::JoinSet;
use tokio_rustls::TlsConnector;

use crate::background::Background;
use crate::certificate::{self, Fingerprint};
use crate::crypto::{cnsa2_provider, default_provider};
use crate::failure::{self, FileError};

mod pool;

use pool::Pool;

type Body = BoxBody<Bytes, hyper::Error>;

/// The name of the global that holds the base URL of the proxy in each webview.
pub const GLOBAL: &str = "__SYNNAX_TLS_PROXY__";

/// The name of the global that holds why the proxy did not start, in each webview. Its
/// value is an object, so the page can style the path and the variable:
///
/// - `kind`: `"missing"`, `"unreadable"`, or `"no_certificate"` for a bad CA file,
///   `"file"` for another file or folder, else `"other"`.
/// - `path`: the file or folder. Absent for `"other"`.
/// - `variable`: the variable that names the file. A bad CA file only.
/// - `step`: what the Console cannot do, such as `"write to"`. For `"file"` only.
/// - `error`: the text of the cause. Absent for `"no_certificate"`.
pub const ERROR_GLOBAL: &str = "__SYNNAX_TLS_PROXY_ERROR__";

/// The buffer of each direction of a WebSocket, sized to carry a frame of telemetry in
/// few reads.
const SOCKET_BUFFER: usize = 64 * 1024;

/// How long a connection attempt to one address of a Core runs before the next address
/// starts, as RFC 8305 advises.
const CONNECT_STAGGER: Duration = Duration::from_millis(250);

/// How long the proxy tries to reach a Core before it gives up.
const CONNECT_TIMEOUT: Duration = Duration::from_secs(10);

/// The variable that names a PEM file of CA certificates to trust, as for the client
/// libraries.
pub const CA_CERT_VAR: &str = "SYNNAX_CLIENT_CA_CERT";

/// Returns the path in value, the value of [`CA_CERT_VAR`], with its white space
/// trimmed. An empty value is the same as no value, as for the client libraries.
fn ca_path(value: Option<&OsStr>) -> Option<PathBuf> {
    let value = value?;
    let Some(text) = value.to_str() else {
        return Some(PathBuf::from(value));
    };
    let text = text.trim();
    (!text.is_empty()).then(|| PathBuf::from(text))
}

/// Binds the proxy and returns it with its base URL. It serves the Console's pages and
/// the dev server at `dev`, and trusts the CA file that `ca`, the value of
/// [`CA_CERT_VAR`], names. It uses no OpenSSL, which can still load.
pub fn start(dev: Option<String>, ca: Option<&OsStr>) -> io::Result<(Proxy, String)> {
    let proxy = Proxy::bind(origins(dev), extra_roots(ca)?)?;
    let url = proxy.url()?;
    Ok((proxy, url))
}

/// Returns a TLS 1.3 client configuration with the CNSA 2.0 provider. It trusts the
/// certificates that the operating system trusts, as the webview does, and the CA
/// certificates in the PEM file that `ca`, the value of [`CA_CERT_VAR`], names.
pub fn config(ca: Option<&OsStr>) -> io::Result<ClientConfig> {
    config_trusting(extra_roots(ca)?, cnsa2_provider())
}

fn extra_roots(ca: Option<&OsStr>) -> io::Result<Vec<CertificateDer<'static>>> {
    match ca_path(ca).as_deref() {
        Some(path) => ca_roots(path),
        None => Ok(Vec::new()),
    }
}

fn config_trusting(
    roots: Vec<CertificateDer<'static>>,
    provider: CryptoProvider,
) -> io::Result<ClientConfig> {
    let provider = Arc::new(provider);
    let verifier =
        Verifier::new_with_extra_roots(roots, provider.clone()).map_err(io::Error::other)?;
    config_with(provider, Arc::new(verifier)).map_err(io::Error::other)
}

/// What is wrong with the CA file that [`CA_CERT_VAR`] names.
#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Serialize)]
#[serde(rename_all = "snake_case")]
pub enum CaErrorKind {
    Missing,
    Unreadable,
    NoCertificate,
}

/// Why the proxy cannot trust the CA file that [`CA_CERT_VAR`] names.
#[derive(Debug)]
pub struct CaError {
    pub kind: CaErrorKind,
    pub path: PathBuf,
    /// The text of the cause. None for [`CaErrorKind::NoCertificate`].
    pub cause: Option<String>,
}

impl std::fmt::Display for CaError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let path = self.path.display();
        match &self.cause {
            Some(cause) => write!(f, "cannot read {path}, which {CA_CERT_VAR} names: {cause}"),
            None => write!(
                f,
                "{path}, which {CA_CERT_VAR} names, holds no PEM certificate"
            ),
        }
    }
}

impl std::error::Error for CaError {}

/// Returns the certificates in the PEM file at path. A file with no certificate is an
/// error, so a wrong file never leaves the user's CA out with no word.
fn ca_roots(path: &Path) -> io::Result<Vec<CertificateDer<'static>>> {
    let fail = |io_kind: io::ErrorKind, kind: CaErrorKind, cause: Option<String>| {
        io::Error::new(
            io_kind,
            CaError {
                kind,
                path: path.to_path_buf(),
                cause,
            },
        )
    };
    let certs = CertificateDer::pem_file_iter(path)
        .and_then(|certs| certs.collect::<Result<Vec<_>, _>>())
        .map_err(|e| match e {
            pem::Error::Io(e) if e.kind() == io::ErrorKind::NotFound => {
                fail(e.kind(), CaErrorKind::Missing, Some(e.to_string()))
            }
            e => fail(
                io::ErrorKind::Other,
                CaErrorKind::Unreadable,
                Some(e.to_string()),
            ),
        })?;
    if certs.is_empty() {
        return Err(fail(
            io::ErrorKind::InvalidData,
            CaErrorKind::NoCertificate,
            None,
        ));
    }
    Ok(certs)
}

/// Returns the value of [`ERROR_GLOBAL`] for an error from [`start`]. Its text is for a
/// user.
fn error_value(error: &io::Error) -> serde_json::Value {
    if let Some(ca) = failure::find::<CaError>(error) {
        let mut value = serde_json::json!({
            "kind": ca.kind,
            "path": ca.path.display().to_string(),
            "variable": CA_CERT_VAR,
        });
        if let Some(cause) = &ca.cause {
            value["error"] = failure::text(cause).into();
        }
        return value;
    }
    if let Some(file) = failure::find::<FileError>(error) {
        return serde_json::json!({
            "kind": "file",
            "step": file.step,
            "path": file.path.display().to_string(),
            "error": failure::text(&file.source),
        });
    }
    serde_json::json!({ "kind": "other", "error": failure::text(error) })
}

pub(crate) fn config_with(
    provider: Arc<CryptoProvider>,
    verifier: Arc<dyn ServerCertVerifier>,
) -> Result<ClientConfig, rustls::Error> {
    let mut config = ClientConfig::builder_with_provider(provider)
        .with_protocol_versions(&[&rustls::version::TLS13])?
        .dangerous()
        .with_custom_certificate_verifier(verifier)
        .with_no_client_auth();
    // A WebSocket upgrade needs HTTP/1.1.
    config.alpn_protocols = vec![b"http/1.1".to_vec()];
    Ok(config)
}

/// Returns the origins of the Console's own pages. `dev` is the origin of the dev
/// server in a dev build.
pub fn origins(dev: Option<String>) -> Vec<String> {
    let mut origins = vec![
        "tauri://localhost".to_string(),
        "http://tauri.localhost".to_string(),
        "https://tauri.localhost".to_string(),
    ];
    origins.extend(dev);
    origins
}

/// Returns why the TLS of the proxy failed after the start, in the shape of the value of
/// [`ERROR_GLOBAL`], or None when it works. Waits until one of them is sure.
pub async fn failure(tls: &Background<Connectors>) -> Option<serde_json::Value> {
    tls.get().await.err().map(|e| error_value(&e))
}

/// Returns a plugin that tells each page of each webview how the proxy started: it sets
/// the global [`GLOBAL`] to the base URL of a running proxy, or [`ERROR_GLOBAL`] to the
/// error that stopped it. The TLS of a running proxy can still fail: see [`failure`].
pub fn plugin<R: tauri::Runtime>(
    started: &io::Result<(Proxy, String)>,
) -> tauri::plugin::TauriPlugin<R> {
    let script = match started {
        Ok((_, url)) => script(GLOBAL, url.as_str().into()),
        Err(e) => script(ERROR_GLOBAL, error_value(e)),
    };
    tauri::plugin::Builder::new("tls-proxy")
        .js_init_script(script)
        .build()
}

fn script(global: &str, value: serde_json::Value) -> String {
    format!("Object.defineProperty(window, \"{global}\", {{ value: {value} }});")
}

/// A loopback listener, bound and ready to serve.
pub struct Proxy {
    listener: std::net::TcpListener,
    secret: String,
    origins: Vec<String>,
    roots: Vec<CertificateDer<'static>>,
    #[cfg(test)]
    closed: Arc<tokio::sync::watch::Sender<usize>>,
}

/// The TLS of the modes that trust the same certificates as the webview.
#[derive(Clone)]
pub struct Connectors {
    cnsa2: TlsConnector,
    default: TlsConnector,
}

impl Connectors {
    fn new(cnsa2: ClientConfig, default: ClientConfig) -> Self {
        Self {
            cnsa2: Arc::new(cnsa2).into(),
            default: Arc::new(default).into(),
        }
    }
}

struct Shared {
    secret: String,
    origins: Vec<String>,
    tls: Background<Connectors>,
    pool: Arc<Pool>,
    /// Counts the connections to a Core that ended, so a spec can wait for one.
    #[cfg(test)]
    closed: Arc<tokio::sync::watch::Sender<usize>>,
}

impl Proxy {
    /// Binds a free port of 127.0.0.1 and picks a new secret. The proxy serves requests
    /// from the given origins, and trusts roots besides the certificates that the
    /// operating system trusts.
    pub fn bind(origins: Vec<String>, roots: Vec<CertificateDer<'static>>) -> io::Result<Self> {
        let listener = std::net::TcpListener::bind((Ipv4Addr::LOCALHOST, 0))?;
        listener.set_nonblocking(true)?;
        let mut secret = [0u8; 32];
        // The page needs the secret before OpenSSL loads.
        getrandom::fill(&mut secret).map_err(|e| io::Error::other(e.to_string()))?;
        Ok(Self {
            listener,
            secret: URL_SAFE_NO_PAD.encode(secret),
            origins,
            roots,
            #[cfg(test)]
            closed: Arc::new(tokio::sync::watch::Sender::new(0)),
        })
    }

    /// Returns the base URL of the proxy: its address and secret.
    pub fn url(&self) -> io::Result<String> {
        let addr = self.listener.local_addr()?;
        Ok(format!("http://{addr}/{}", self.secret))
    }

    /// Prepares the TLS of the proxy once OpenSSL is ready.
    pub fn connectors(&self, openssl: &Background<()>) -> Background<Connectors> {
        let roots = self.roots.clone();
        openssl.then(move |()| {
            Ok(Connectors::new(
                config_trusting(roots.clone(), cnsa2_provider())?,
                config_trusting(roots, default_provider())?,
            ))
        })
    }

    /// Serves connections until the runtime stops. Must run in a Tokio runtime. Each
    /// request waits for tls, and fails when tls failed. Logs the error when it cannot
    /// serve.
    pub async fn serve(self, tls: Background<Connectors>) {
        let shared = Arc::new(Shared {
            secret: self.secret,
            origins: self.origins,
            tls,
            pool: Arc::default(),
            #[cfg(test)]
            closed: self.closed,
        });
        let listener = match TcpListener::from_std(self.listener) {
            Ok(listener) => listener,
            Err(e) => {
                eprintln!("tls proxy: cannot serve: {e}");
                return;
            }
        };
        let pool = shared.pool.clone();
        tokio::spawn(async move { pool.close_idle().await });
        loop {
            let stream = match listener.accept().await {
                Ok((stream, _)) => stream,
                Err(e) => {
                    eprintln!("tls proxy: accept failed: {e}");
                    // a full file table fails each accept at once
                    tokio::time::sleep(Duration::from_millis(50)).await;
                    continue;
                }
            };
            tokio::spawn(serve_connection(stream, shared.clone()));
        }
    }
}

/// Starts the mode of a path that names the CA that a person accepted.
const CA_PREFIX: &str = "ca=";

/// Which algorithms a connection uses, and which certificates it trusts.
#[derive(Clone, PartialEq, Debug)]
enum Mode {
    /// The CNSA 2.0 algorithms.
    Cnsa2,
    /// The default algorithms of the FIPS module.
    Default,
    /// The default algorithms, and only the CA that a person accepted for the Core.
    Ca(Fingerprint),
}

impl Mode {
    /// Returns the mode that a segment of a path names, or None when it names none.
    fn parse(segment: &str) -> Option<Self> {
        match segment {
            "cnsa2" => Some(Self::Cnsa2),
            "default" => Some(Self::Default),
            _ => Some(Self::Ca(segment.strip_prefix(CA_PREFIX)?.parse().ok()?)),
        }
    }
}

/// The Core that a request names.
#[derive(Clone, PartialEq, Debug)]
struct Target {
    host: String,
    port: u16,
    mode: Mode,
}

/// Returns the host without the brackets of an IPv6 address.
pub(crate) fn bare_host(host: &str) -> &str {
    host.trim_start_matches('[').trim_end_matches(']')
}

impl Target {
    /// Returns the target of uri and the path and query to send to it, or None when uri
    /// does not start with the secret, a mode, a host, and a port.
    fn parse(uri: &Uri, secret: &str) -> Option<(Self, Uri)> {
        let (first, rest) = uri.path().strip_prefix('/')?.split_once('/')?;
        if !equal(first.as_bytes(), secret.as_bytes()) {
            return None;
        }
        let mut segments = rest.splitn(4, '/');
        let mode = Mode::parse(segments.next()?)?;
        let host = percent_encoding::percent_decode_str(segments.next()?)
            .decode_utf8()
            .ok()?
            .into_owned();
        let port = segments.next()?.parse().ok().filter(|&p| p != 0)?;
        let mut path = format!("/{}", segments.next().unwrap_or(""));
        if let Some(query) = uri.query() {
            path = format!("{path}?{query}");
        }
        let target = Self { host, port, mode };
        target.server_name()?;
        Some((target, path.parse().ok()?))
    }

    fn bare_host(&self) -> &str {
        bare_host(&self.host)
    }

    fn server_name(&self) -> Option<ServerName<'static>> {
        ServerName::try_from(self.bare_host().to_string()).ok()
    }

    fn authority(&self) -> String {
        match self.bare_host() {
            host if host.contains(':') => format!("[{host}]:{}", self.port),
            host => format!("{host}:{}", self.port),
        }
    }
}

/// Compares a and b in time that does not depend on where they differ.
fn equal(a: &[u8], b: &[u8]) -> bool {
    a.len() == b.len() && a.iter().zip(b).fold(0, |acc, (x, y)| acc | (x ^ y)) == 0
}

async fn serve_connection(stream: TcpStream, shared: Arc<Shared>) {
    let _ = stream.set_nodelay(true);
    let service = service_fn(move |req| {
        let shared = shared.clone();
        async move {
            let res = handle(req, shared).await;
            if let Err(e) = &res {
                eprintln!("tls proxy: {e}");
            }
            res
        }
    });
    // A webview that closes a connection is not an error of the proxy.
    let _ = hyper::server::conn::http1::Builder::new()
        .serve_connection(TokioIo::new(stream), service)
        .with_upgrades()
        .await;
}

/// Sends req on to the Core it names. An error closes the webview connection without
/// a response.
async fn handle(mut req: Request<Incoming>, shared: Arc<Shared>) -> io::Result<Response<Body>> {
    let origin = req.headers().get(ORIGIN).and_then(|o| o.to_str().ok());
    if !origin.is_some_and(|o| shared.origins.iter().any(|allowed| allowed == o)) {
        return Ok(empty(StatusCode::FORBIDDEN));
    }
    let Some((target, path)) = Target::parse(req.uri(), &shared.secret) else {
        return Ok(empty(StatusCode::NOT_FOUND));
    };
    *req.uri_mut() = path;
    req.headers_mut().insert(
        HOST,
        HeaderValue::from_str(&target.authority()).map_err(io::Error::other)?,
    );
    if is_upgrade(&req) {
        return upgrade(req, &shared, &target).await;
    }
    while let Some(mut sender) = shared.pool.take(&target).await {
        match sender.try_send_request(req).await {
            Ok(res) => return Ok(shared.pool.respond(target, sender, res)),
            // The Core can close an idle connection while the request is on its way.
            // Only a request that was not sent goes on another connection, so the Core
            // never gets one twice.
            Err(mut e) => match e.take_message() {
                Some(unsent) => req = unsent,
                None => return Err(io::Error::other(e.into_error())),
            },
        }
    }
    let mut sender = open(&shared, &target).await?;
    let res = sender.send_request(req).await.map_err(io::Error::other)?;
    Ok(shared.pool.respond(target, sender, res))
}

fn is_upgrade<B>(req: &Request<B>) -> bool {
    req.headers().contains_key(UPGRADE)
        && req
            .headers()
            .get_all(CONNECTION)
            .iter()
            .filter_map(|v| v.to_str().ok())
            .flat_map(|v| v.split(','))
            .any(|token| token.trim().eq_ignore_ascii_case("upgrade"))
}

/// Sends a WebSocket upgrade on a connection of its own, and once the Core switches
/// protocols, copies bytes both ways until either side closes.
async fn upgrade(
    mut req: Request<Incoming>,
    shared: &Shared,
    target: &Target,
) -> io::Result<Response<Body>> {
    let mut sender = open(shared, target).await?;
    let webview = hyper::upgrade::on(&mut req);
    let mut res = sender.send_request(req).await.map_err(io::Error::other)?;
    if res.status() == StatusCode::SWITCHING_PROTOCOLS {
        let core = hyper::upgrade::on(&mut res);
        tokio::spawn(async move {
            match tokio::try_join!(webview, core) {
                Ok((webview, core)) => {
                    let _ = tokio::io::copy_bidirectional_with_sizes(
                        &mut TokioIo::new(webview),
                        &mut TokioIo::new(core),
                        SOCKET_BUFFER,
                        SOCKET_BUFFER,
                    )
                    .await;
                }
                Err(e) => eprintln!("tls proxy: upgrade failed: {e}"),
            }
        });
    }
    Ok(res.map(BodyExt::boxed))
}

/// Opens a TLS connection to the Core at target.
async fn open(shared: &Shared, target: &Target) -> io::Result<SendRequest<Incoming>> {
    let name = target
        .server_name()
        .ok_or_else(|| io::Error::other("invalid host"))?;
    // It is first, so a Core does not drop a connection that waits for OpenSSL.
    let connectors = shared.tls.get().await?;
    let tcp = connect(target.bare_host(), target.port)
        .await
        .map_err(|e| {
            io::Error::new(
                e.kind(),
                format!("cannot reach {}: {e}", target.authority()),
            )
        })?;
    tcp.set_nodelay(true)?;
    let connector = match target.mode {
        Mode::Cnsa2 => connectors.cnsa2,
        Mode::Default => connectors.default,
        Mode::Ca(ca) => TlsConnector::from(Arc::new(certificate::config(ca)?)),
    };
    let tls = connector.connect(name, tcp).await.map_err(|e| {
        io::Error::new(
            e.kind(),
            format!("TLS to {} failed: {e}", target.authority()),
        )
    })?;
    let (sender, conn) = hyper::client::conn::http1::handshake(TokioIo::new(tls))
        .await
        .map_err(io::Error::other)?;
    #[cfg(test)]
    let closed = shared.closed.clone();
    tokio::spawn(async move {
        if let Err(e) = conn.with_upgrades().await {
            eprintln!("tls proxy: connection failed: {e}");
        }
        #[cfg(test)]
        closed.send_modify(|n| *n += 1);
    });
    Ok(sender)
}

/// Connects to the first address of host that answers, in the manner of RFC 8305: the
/// addresses alternate between IPv6 and IPv4, and each one starts when the one before
/// fails or after [`CONNECT_STAGGER`].
pub(crate) async fn connect(host: &str, port: u16) -> io::Result<TcpStream> {
    let attempt = async {
        let addrs = tokio::net::lookup_host((host, port)).await?.collect();
        race(interleave(addrs), CONNECT_STAGGER).await
    };
    tokio::time::timeout(CONNECT_TIMEOUT, attempt)
        .await
        .map_err(|_| io::Error::new(io::ErrorKind::TimedOut, "connect timed out"))?
}

/// Orders addrs so that the families alternate, starting with the family of the first.
fn interleave(addrs: Vec<SocketAddr>) -> Vec<SocketAddr> {
    let first_v6 = addrs.first().is_some_and(SocketAddr::is_ipv6);
    let (mut first, mut second): (VecDeque<_>, VecDeque<_>) =
        addrs.into_iter().partition(|a| a.is_ipv6() == first_v6);
    let mut ordered = Vec::with_capacity(first.len() + second.len());
    while !first.is_empty() || !second.is_empty() {
        ordered.extend(first.pop_front());
        ordered.extend(second.pop_front());
    }
    ordered
}

/// Connects to addrs in order, starting each one when the one before fails or after
/// stagger. Returns the first connection, or the last error when all fail.
async fn race(addrs: Vec<SocketAddr>, stagger: Duration) -> io::Result<TcpStream> {
    let mut pending = addrs.into_iter();
    let mut attempts = JoinSet::new();
    let mut last = io::Error::new(io::ErrorKind::NotFound, "no address");
    loop {
        if let Some(addr) = pending.next() {
            attempts.spawn(TcpStream::connect(addr));
        } else if attempts.is_empty() {
            return Err(last);
        }
        let more = pending.len() > 0;
        tokio::select! {
            Some(done) = attempts.join_next() => match done {
                Ok(Ok(tcp)) => return Ok(tcp),
                Ok(Err(e)) => last = e,
                Err(e) => last = io::Error::other(e),
            },
            _ = tokio::time::sleep(stagger), if more => {}
        }
    }
}

fn empty(status: StatusCode) -> Response<Body> {
    let mut res = Response::new(Empty::new().map_err(|never| match never {}).boxed());
    *res.status_mut() = status;
    res
}

#[cfg(test)]
mod tests {
    use std::convert::Infallible;
    use std::sync::atomic::{AtomicUsize, Ordering};

    use http_body_util::Full;
    use rustls::client::WebPkiServerVerifier;
    use rustls::crypto::aws_lc_rs;
    use rustls::pki_types::PrivateKeyDer;
    use rustls::{RootCertStore, ServerConfig};
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio_rustls::TlsAcceptor;

    use super::*;
    use crate::certificate::testutil::{Authority, Identity};

    const CA: &[u8] = include_bytes!("../testdata/test_ca.pem");
    const CERT: &[u8] = include_bytes!("../testdata/test_cert.pem");
    const KEY: &[u8] = include_bytes!("../testdata/test_key.pem");
    const CONSOLE: &str = "tauri://localhost";
    /// The address of each test Core. "localhost" also resolves to ::1, where another
    /// process can listen on the same port and take the connection.
    const CORE_HOST: &str = "127.0.0.1";

    const UNANSWERED: &str = "/unanswered";

    /// A test Core: HTTP/1.1 over TLS. It answers with the body it received and the TLS
    /// parameters of the connection, and echoes five bytes after an upgrade. It refuses
    /// an upgrade to the protocol "refuse" with 400. It closes the connection of a
    /// request for [`UNANSWERED`] once it has the request.
    struct Core {
        port: u16,
        connections: Arc<AtomicUsize>,
        unanswered: Arc<AtomicUsize>,
        tasks: Arc<std::sync::Mutex<Vec<tokio::task::AbortHandle>>>,
    }

    impl Core {
        /// Closes each open connection, as a Core does to an idle one.
        fn close_connections(&self) {
            for task in self.tasks.lock().unwrap().drain(..) {
                task.abort();
            }
        }
    }

    /// Returns the algorithms of a CNSA 2.0 Core, from another library than the proxy.
    fn cnsa2_core() -> CryptoProvider {
        CryptoProvider {
            cipher_suites: vec![aws_lc_rs::cipher_suite::TLS13_AES_256_GCM_SHA384],
            kx_groups: vec![aws_lc_rs::kx_group::MLKEM1024],
            ..aws_lc_rs::default_provider()
        }
    }

    async fn start_core(provider: CryptoProvider) -> Core {
        let chain = CertificateDer::pem_slice_iter(CERT)
            .collect::<Result<Vec<_>, _>>()
            .unwrap();
        let key = PrivateKeyDer::from_pem_slice(KEY).unwrap();
        start_core_as(Identity { chain, key }, provider).await
    }

    async fn start_core_as(Identity { chain, key }: Identity, provider: CryptoProvider) -> Core {
        let mut config = ServerConfig::builder_with_provider(Arc::new(provider))
            .with_protocol_versions(&[&rustls::version::TLS13])
            .unwrap()
            .with_no_client_auth()
            .with_single_cert(chain, key)
            .unwrap();
        config.alpn_protocols = vec![b"http/1.1".to_vec()];
        let acceptor = TlsAcceptor::from(Arc::new(config));
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let port = listener.local_addr().unwrap().port();
        let connections = Arc::new(AtomicUsize::new(0));
        let tasks = Arc::new(std::sync::Mutex::new(Vec::new()));
        let unanswered = Arc::new(AtomicUsize::new(0));
        let (counted, spawned) = (connections.clone(), tasks.clone());
        let lost = unanswered.clone();
        tokio::spawn(async move {
            loop {
                let (tcp, _) = listener.accept().await.unwrap();
                let task = tokio::spawn(serve_core(
                    acceptor.clone(),
                    tcp,
                    counted.clone(),
                    lost.clone(),
                ));
                spawned.lock().unwrap().push(task.abort_handle());
            }
        });
        Core {
            port,
            connections,
            unanswered,
            tasks,
        }
    }

    async fn serve_core(
        acceptor: TlsAcceptor,
        tcp: TcpStream,
        connections: Arc<AtomicUsize>,
        unanswered: Arc<AtomicUsize>,
    ) {
        let Ok(tls) = acceptor.accept(tcp).await else {
            return;
        };
        connections.fetch_add(1, Ordering::SeqCst);
        let session = tls.get_ref().1;
        let group = format!(
            "{:?}",
            session.negotiated_key_exchange_group().unwrap().name()
        );
        let suite = format!("{:?}", session.negotiated_cipher_suite().unwrap().suite());
        let service = service_fn(move |req: Request<Incoming>| {
            let (group, suite, unanswered) = (group.clone(), suite.clone(), unanswered.clone());
            async move {
                if req.uri() == UNANSWERED {
                    unanswered.fetch_add(1, Ordering::SeqCst);
                    return Err(io::Error::other("no answer"));
                }
                respond(req, group, suite).await.map_err(|e| match e {})
            }
        });
        let _ = hyper::server::conn::http1::Builder::new()
            .serve_connection(TokioIo::new(tls), service)
            .with_upgrades()
            .await;
    }

    async fn respond(
        mut req: Request<Incoming>,
        group: String,
        suite: String,
    ) -> Result<Response<Full<Bytes>>, Infallible> {
        if req.headers().get(UPGRADE).is_some_and(|u| u == "refuse") {
            return Ok(Response::builder()
                .status(StatusCode::BAD_REQUEST)
                .body(Full::default())
                .unwrap());
        }
        if req.headers().contains_key(UPGRADE) {
            let upgraded = hyper::upgrade::on(&mut req);
            tokio::spawn(async move {
                let mut io = TokioIo::new(upgraded.await.unwrap());
                let mut buf = [0u8; 5];
                io.read_exact(&mut buf).await.unwrap();
                io.write_all(&buf).await.unwrap();
            });
            return Ok(Response::builder()
                .status(StatusCode::SWITCHING_PROTOCOLS)
                .header(UPGRADE, "echo")
                .header(CONNECTION, "upgrade")
                .body(Full::default())
                .unwrap());
        }
        let host = req.headers()[HOST].to_str().unwrap().to_string();
        let path = req.uri().to_string();
        let body = req.into_body().collect().await.unwrap().to_bytes();
        Ok(Response::builder()
            .header("x-group", group)
            .header("x-suite", suite)
            .header("x-host", host)
            .header("x-path", path)
            .body(Full::new(body))
            .unwrap())
    }

    fn verifier(roots: &[u8], provider: &Arc<CryptoProvider>) -> Arc<WebPkiServerVerifier> {
        let mut store = RootCertStore::empty();
        for cert in CertificateDer::pem_slice_iter(roots) {
            store.add(cert.unwrap()).unwrap();
        }
        WebPkiServerVerifier::builder_with_provider(Arc::new(store), provider.clone())
            .build()
            .unwrap()
    }

    /// Starts a proxy that trusts the certificates of roots and returns its base URL.
    fn start_proxy(roots: &[u8]) -> String {
        start_proxy_with(roots, None).0
    }

    /// Starts a proxy as start_proxy does, that also serves the dev server at dev, and
    /// returns its base URL and the count of the connections to a Core that ended.
    fn start_proxy_with(
        roots: &[u8],
        dev: Option<&str>,
    ) -> (String, Arc<tokio::sync::watch::Sender<usize>>) {
        let config = |provider: CryptoProvider| {
            let provider = Arc::new(provider);
            config_with(provider.clone(), verifier(roots, &provider)).unwrap()
        };
        let connectors = Connectors::new(config(cnsa2_provider()), config(default_provider()));
        let proxy = Proxy::bind(origins(dev.map(str::to_string)), Vec::new()).unwrap();
        let url = proxy.url().unwrap();
        let closed = proxy.closed.clone();
        tokio::spawn(proxy.serve(Background::run(move || Ok(connectors))));
        (url, closed)
    }

    /// Opens a connection to the proxy at base.
    async fn connect(base: &str) -> SendRequest<String> {
        let addr = base
            .trim_start_matches("http://")
            .split('/')
            .next()
            .unwrap();
        let tcp = TcpStream::connect(addr).await.unwrap();
        let (sender, conn) = hyper::client::conn::http1::handshake(TokioIo::new(tcp))
            .await
            .unwrap();
        tokio::spawn(conn.with_upgrades());
        sender
    }

    /// Returns a POST of body to path under the secret of the proxy at base.
    fn request(base: &str, path: &str, origin: Option<&str>, body: &str) -> Request<String> {
        let secret = base.rsplit('/').next().unwrap();
        let mut req = Request::post(format!("/{secret}{path}")).header(HOST, "127.0.0.1");
        if let Some(origin) = origin {
            req = req.header(ORIGIN, origin);
        }
        req.body(body.to_string()).unwrap()
    }

    async fn text(res: Response<Incoming>) -> String {
        let bytes = res.into_body().collect().await.unwrap().to_bytes();
        String::from_utf8(bytes.to_vec()).unwrap()
    }

    #[tokio::test]
    async fn forwards_a_request_over_ml_kem_1024_and_aes_256_gcm() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        let path = format!(
            "/cnsa2/{CORE_HOST}/{}/api/v1/auth/session/create?a=1",
            core.port
        );
        let res = sender
            .send_request(request(&base, &path, Some(CONSOLE), "hello"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let header = |name: &str| res.headers()[name].to_str().unwrap().to_string();
        assert_eq!(header("x-group"), "MLKEM1024");
        assert_eq!(header("x-suite"), "TLS13_AES_256_GCM_SHA384");
        assert_eq!(header("x-host"), format!("{CORE_HOST}:{}", core.port));
        assert_eq!(header("x-path"), "/api/v1/auth/session/create?a=1");
        assert_eq!(text(res).await, "hello");
    }

    #[tokio::test]
    async fn reuses_one_tls_connection_for_one_webview_connection() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        for body in ["one", "two", "three"] {
            let res = sender
                .send_request(request(&base, &path, Some(CONSOLE), body))
                .await
                .unwrap();
            assert_eq!(text(res).await, body);
        }
        assert_eq!(core.connections.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn reopens_the_connection_after_the_core_closes_it() {
        let core = start_core(cnsa2_core()).await;
        let (base, closed) = start_proxy_with(CA, None);
        let mut closed = closed.subscribe();
        let mut sender = connect(&base).await;
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        for (n, body) in ["one", "two"].into_iter().enumerate() {
            let res = sender
                .send_request(request(&base, &path, Some(CONSOLE), body))
                .await
                .unwrap();
            assert_eq!(text(res).await, body);
            core.close_connections();
            let ended = closed.wait_for(|&count| count > n);
            tokio::time::timeout(Duration::from_secs(5), ended)
                .await
                .unwrap()
                .unwrap();
        }
        assert_eq!(core.connections.load(Ordering::SeqCst), 2);
    }

    #[tokio::test]
    async fn keeps_a_connection_to_each_core() {
        let (first, second) = (
            start_core(cnsa2_core()).await,
            start_core(cnsa2_core()).await,
        );
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        for core in [&first, &second, &first] {
            let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
            let res = sender
                .send_request(request(&base, &path, Some(CONSOLE), ""))
                .await
                .unwrap();
            let host = res.headers()["x-host"].to_str().unwrap().to_string();
            assert_eq!(host, format!("{CORE_HOST}:{}", core.port));
        }
        assert_eq!(first.connections.load(Ordering::SeqCst), 1);
        assert_eq!(second.connections.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn reuses_one_tls_connection_for_another_webview_connection() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        for body in ["one", ""] {
            let mut sender = connect(&base).await;
            let res = sender
                .send_request(request(&base, &path, Some(CONSOLE), body))
                .await
                .unwrap();
            assert_eq!(text(res).await, body);
        }
        assert_eq!(core.connections.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn sends_a_request_once_when_the_core_closes_without_an_answer() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let answered = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        let unanswered = format!("/cnsa2/{CORE_HOST}/{}{UNANSWERED}", core.port);
        let mut sender = connect(&base).await;
        let res = sender
            .send_request(request(&base, &answered, Some(CONSOLE), "one"))
            .await
            .unwrap();
        assert_eq!(text(res).await, "one");
        assert!(closes_without_answer(&base, &unanswered).await);
        assert_eq!(core.unanswered.load(Ordering::SeqCst), 1);
        assert_eq!(core.connections.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn serves_the_dev_server_in_a_dev_build() {
        let core = start_core(cnsa2_core()).await;
        let dev = "http://localhost:1420";
        let (base, _) = start_proxy_with(CA, Some(dev));
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        for origin in [dev, CONSOLE] {
            let mut sender = connect(&base).await;
            let res = sender
                .send_request(request(&base, &path, Some(origin), "dev"))
                .await
                .unwrap();
            assert_eq!(text(res).await, "dev");
        }
    }

    #[tokio::test]
    async fn gives_the_answer_of_a_core_that_refuses_an_upgrade() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        let path = format!("/cnsa2/{CORE_HOST}/{}/api/v1/frame/stream", core.port);
        let mut req = request(&base, &path, Some(CONSOLE), "");
        *req.method_mut() = hyper::Method::GET;
        req.headers_mut()
            .insert(UPGRADE, HeaderValue::from_static("refuse"));
        req.headers_mut()
            .insert(CONNECTION, HeaderValue::from_static("Upgrade"));
        let res = sender.send_request(req).await.unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
    }

    #[tokio::test]
    async fn carries_the_bytes_of_an_upgraded_connection_both_ways() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        let path = format!("/cnsa2/{CORE_HOST}/{}/api/v1/frame/stream", core.port);
        let mut req = request(&base, &path, Some(CONSOLE), "");
        *req.method_mut() = hyper::Method::GET;
        req.headers_mut()
            .insert(UPGRADE, HeaderValue::from_static("echo"));
        req.headers_mut()
            .insert(CONNECTION, HeaderValue::from_static("Upgrade"));
        let res = sender.send_request(req).await.unwrap();
        assert_eq!(res.status(), StatusCode::SWITCHING_PROTOCOLS);
        let mut io = TokioIo::new(hyper::upgrade::on(res).await.unwrap());
        io.write_all(b"frame").await.unwrap();
        let mut buf = [0u8; 5];
        io.read_exact(&mut buf).await.unwrap();
        assert_eq!(&buf, b"frame");
    }

    #[tokio::test]
    async fn refuses_a_request_without_the_secret() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        let req = Request::post(format!("/wrong/cnsa2/{CORE_HOST}/{}/a", core.port))
            .header(ORIGIN, CONSOLE)
            .body(String::new())
            .unwrap();
        let res = sender.send_request(req).await.unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        assert_eq!(core.connections.load(Ordering::SeqCst), 0);
    }

    #[tokio::test]
    async fn refuses_a_request_from_another_origin_or_none() {
        let core = start_core(cnsa2_core()).await;
        let base = start_proxy(CA);
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        for origin in [Some("https://example.com"), None] {
            let mut sender = connect(&base).await;
            let res = sender
                .send_request(request(&base, &path, origin, ""))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::FORBIDDEN);
        }
        assert_eq!(core.connections.load(Ordering::SeqCst), 0);
    }

    /// Reports whether the proxy closes the connection without an answer.
    async fn closes_without_answer(base: &str, path: &str) -> bool {
        let mut sender = connect(base).await;
        sender
            .send_request(request(base, path, Some(CONSOLE), ""))
            .await
            .is_err_and(|e| e.is_incomplete_message())
    }

    #[tokio::test]
    async fn closes_the_connection_when_the_core_does_not_offer_ml_kem_1024() {
        let classical = CryptoProvider {
            kx_groups: vec![aws_lc_rs::kx_group::X25519],
            ..aws_lc_rs::default_provider()
        };
        let core = start_core(classical).await;
        let base = start_proxy(CA);
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        assert!(closes_without_answer(&base, &path).await);
    }

    #[tokio::test]
    async fn closes_the_connection_when_the_certificate_is_not_trusted() {
        let core = start_core(cnsa2_core()).await;
        // The leaf is no CA, so no chain ends at it.
        let base = start_proxy(CERT);
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        assert!(closes_without_answer(&base, &path).await);
        assert_eq!(core.connections.load(Ordering::SeqCst), 0);
    }

    #[tokio::test]
    async fn gives_each_mode_its_algorithms() {
        // The Core takes the groups of both modes, so the proxy picks.
        let both = CryptoProvider {
            kx_groups: vec![
                aws_lc_rs::kx_group::X25519MLKEM768,
                aws_lc_rs::kx_group::MLKEM1024,
            ],
            ..aws_lc_rs::default_provider()
        };
        let core = start_core(both).await;
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        for (mode, group) in [
            ("default", "X25519MLKEM768"),
            ("cnsa2", "MLKEM1024"),
            ("default", "X25519MLKEM768"),
        ] {
            let path = format!("/{mode}/{CORE_HOST}/{}/a", core.port);
            let res = sender
                .send_request(request(&base, &path, Some(CONSOLE), ""))
                .await
                .unwrap();
            assert_eq!(res.headers()["x-group"], group, "{mode}");
        }
    }

    #[tokio::test]
    async fn reaches_a_core_without_ml_kem_in_the_default_mode_only() {
        let classical = CryptoProvider {
            kx_groups: vec![aws_lc_rs::kx_group::SECP256R1],
            ..aws_lc_rs::default_provider()
        };
        let core = start_core(classical).await;
        let base = start_proxy(CA);
        let path = |mode: &str| format!("/{mode}/{CORE_HOST}/{}/a", core.port);
        let mut sender = connect(&base).await;
        let res = sender
            .send_request(request(&base, &path("default"), Some(CONSOLE), "hello"))
            .await
            .unwrap();
        assert_eq!(text(res).await, "hello");
        assert!(closes_without_answer(&base, &path("cnsa2")).await);
    }

    /// Starts a Core with the identity and the default algorithms.
    async fn start_default_core(identity: Identity) -> Core {
        start_core_as(identity, aws_lc_rs::default_provider()).await
    }

    #[tokio::test]
    async fn forwards_a_request_to_a_core_whose_ca_a_person_accepted() {
        let ca = Authority::new();
        let core = start_default_core(ca.sign()).await;
        // The roots of the CNSA 2.0 connections do not hold this CA.
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        let fingerprint = ca.fingerprint();
        let path = format!("/ca={fingerprint}/{CORE_HOST}/{}/api/v1/a?b=1", core.port);
        for body in ["one", "two"] {
            let res = sender
                .send_request(request(&base, &path, Some(CONSOLE), body))
                .await
                .unwrap();
            assert_eq!(res.headers()["x-path"], "/api/v1/a?b=1");
            assert_ne!(res.headers()["x-group"], "MLKEM1024");
            assert_eq!(text(res).await, body);
        }
        assert_eq!(core.connections.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn forwards_a_request_to_a_cnsa2_core_with_an_ml_dsa_87_certificate() {
        let ca = Authority::with(&rcgen::PKCS_ML_DSA_87);
        let core = start_core_as(ca.sign(), cnsa2_core()).await;
        let provider = Arc::new(cnsa2_provider());
        let mut roots = RootCertStore::empty();
        roots.add(ca.certificate.clone()).unwrap();
        let verifier =
            WebPkiServerVerifier::builder_with_provider(Arc::new(roots), provider.clone())
                .build()
                .unwrap();
        let config = config_with(provider, verifier).unwrap();
        let proxy = Proxy::bind(origins(None), Vec::new()).unwrap();
        let base = proxy.url().unwrap();
        let connectors = Connectors::new(config.clone(), config);
        tokio::spawn(proxy.serve(Background::run(move || Ok(connectors))));
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        let mut sender = connect(&base).await;
        let res = sender
            .send_request(request(&base, &path, Some(CONSOLE), "hello"))
            .await
            .unwrap();
        assert_eq!(res.headers()["x-group"], "MLKEM1024");
        assert_eq!(text(res).await, "hello");
    }

    #[tokio::test]
    async fn holds_a_request_until_openssl_is_ready() {
        let core = start_core(cnsa2_core()).await;
        let provider = Arc::new(cnsa2_provider());
        let config = config_with(provider.clone(), verifier(CA, &provider)).unwrap();
        let (load, loaded) = std::sync::mpsc::channel::<()>();
        let openssl = Background::run(move || loaded.recv().map_err(io::Error::other));
        let tls = openssl.then(move |()| Ok(Connectors::new(config.clone(), config)));
        let proxy = Proxy::bind(origins(None), Vec::new()).unwrap();
        let base = proxy.url().unwrap();
        tokio::spawn(proxy.serve(tls.clone()));
        let path = format!("/cnsa2/{CORE_HOST}/{}/a", core.port);
        let mut sender = connect(&base).await;
        let mut response =
            std::pin::pin!(sender.send_request(request(&base, &path, Some(CONSOLE), "early")));
        let early = tokio::time::timeout(Duration::from_millis(50), &mut response).await;
        assert!(early.is_err());
        load.send(()).unwrap();
        assert_eq!(text(response.await.unwrap()).await, "early");
        assert_eq!(failure(&tls).await, None);
    }

    #[tokio::test]
    async fn closes_each_connection_when_openssl_does_not_load() {
        let ca = Authority::new();
        let core = start_default_core(ca.sign()).await;
        let proxy = Proxy::bind(origins(None), Vec::new()).unwrap();
        let openssl = Background::run(|| Err(io::Error::other("no module")));
        let tls = proxy.connectors(&openssl);
        let base = proxy.url().unwrap();
        tokio::spawn(proxy.serve(tls.clone()));
        let accepted = format!("ca={}", ca.fingerprint());
        for mode in ["cnsa2", "default", &accepted] {
            let path = format!("/{mode}/{CORE_HOST}/{}/a", core.port);
            assert!(closes_without_answer(&base, &path).await, "{path}");
        }
        assert_eq!(core.connections.load(Ordering::SeqCst), 0);
        assert_eq!(
            failure(&tls).await,
            Some(serde_json::json!({ "kind": "other", "error": "no module" }))
        );
    }

    #[tokio::test]
    async fn prepares_the_tls_of_a_proxy() {
        let (proxy, _) = start(None, None).unwrap();
        let tls = proxy.connectors(&Background::run(|| Ok(())));
        assert_eq!(failure(&tls).await, None);
    }

    #[tokio::test]
    async fn closes_the_connection_when_the_accepted_ca_did_not_sign_the_certificate() {
        let (accepted, other) = (Authority::new(), Authority::new());
        let without_ca = |ca: &Authority| {
            let mut identity = ca.sign();
            identity.chain.truncate(1);
            identity
        };
        // A program in the middle can copy the CA of the Core, but not sign with it.
        let mut copied = other.sign();
        copied.chain.push(accepted.certificate.clone());
        for (name, identity) in [
            ("a changed CA", other.sign()),
            ("a copy of the CA in the middle", copied),
            ("no CA", without_ca(&accepted)),
            ("another host", accepted.sign_for(&["10.0.0.5"], 2020, 2120)),
            (
                "an old certificate",
                accepted.sign_for(&[CORE_HOST], 2020, 2021),
            ),
        ] {
            let core = start_default_core(identity).await;
            let base = start_proxy(CA);
            let path = format!("/ca={}/{CORE_HOST}/{}/a", accepted.fingerprint(), core.port);
            assert!(closes_without_answer(&base, &path).await, "{name}");
            assert_eq!(core.connections.load(Ordering::SeqCst), 0, "{name}");
        }
    }

    #[tokio::test]
    async fn trusts_an_accepted_ca_for_its_own_core_only() {
        let (first, second) = (Authority::new(), Authority::new());
        let core = start_default_core(first.sign()).await;
        let base = start_proxy(CA);
        let mut sender = connect(&base).await;
        let path = |mode: &str| format!("/{mode}/{CORE_HOST}/{}/a", core.port);
        let accepted = path(&format!("ca={}", first.fingerprint()));
        let res = sender
            .send_request(request(&base, &accepted, Some(CONSOLE), "yes"))
            .await
            .unwrap();
        assert_eq!(text(res).await, "yes");
        // The open connection to the Core must not serve a request that names another CA.
        let other = path(&format!("ca={}", second.fingerprint()));
        assert!(
            sender
                .send_request(request(&base, &other, Some(CONSOLE), "no"))
                .await
                .is_err()
        );
        for mode in ["cnsa2", "default"] {
            assert!(closes_without_answer(&base, &path(mode)).await, "{mode}");
        }
        assert_eq!(core.connections.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn closes_the_connection_when_the_core_is_unreachable() {
        let free = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let port = free.local_addr().unwrap().port();
        drop(free);
        let base = start_proxy(CA);
        assert!(closes_without_answer(&base, &format!("/cnsa2/{CORE_HOST}/{port}/a")).await);
    }

    #[test]
    fn alternates_the_address_families() {
        let v4 = |n: u8| SocketAddr::from(([10, 0, 0, n], 1));
        let v6 = |n: u16| SocketAddr::from(([n, 0, 0, 0, 0, 0, 0, 1], 1));
        assert_eq!(
            interleave(vec![v6(1), v6(2), v6(3), v4(1)]),
            [v6(1), v4(1), v6(2), v6(3)]
        );
        assert_eq!(
            interleave(vec![v4(1), v4(2), v6(1), v6(2)]),
            [v4(1), v6(1), v4(2), v6(2)]
        );
        assert!(interleave(Vec::new()).is_empty());
    }

    /// Returns a listener on 127.0.0.1 and the address of a port where none listens.
    async fn listener_and_closed_port() -> (TcpListener, SocketAddr) {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let free = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let closed = free.local_addr().unwrap();
        drop(free);
        (listener, closed)
    }

    #[tokio::test]
    async fn connects_to_the_next_address_at_once_when_one_refuses() {
        let (listener, refused) = listener_and_closed_port().await;
        let open = listener.local_addr().unwrap();
        let start = std::time::Instant::now();
        let tcp = race(vec![refused, open], Duration::from_secs(60))
            .await
            .unwrap();
        assert_eq!(tcp.peer_addr().unwrap(), open);
        assert!(start.elapsed() < Duration::from_secs(5));
    }

    #[tokio::test]
    async fn connects_to_the_next_address_when_one_does_not_answer() {
        let (listener, _) = listener_and_closed_port().await;
        let open = listener.local_addr().unwrap();
        // TEST-NET-1 has no hosts, so a connection to it hangs or fails.
        let blackholed = SocketAddr::from(([192, 0, 2, 1], 9));
        let start = std::time::Instant::now();
        let tcp = race(vec![blackholed, open], Duration::from_millis(50))
            .await
            .unwrap();
        assert_eq!(tcp.peer_addr().unwrap(), open);
        assert!(start.elapsed() < Duration::from_secs(5));
    }

    #[tokio::test]
    async fn gives_the_last_error_when_no_address_answers() {
        let (_, refused) = listener_and_closed_port().await;
        let err = race(vec![refused], CONNECT_STAGGER).await.unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::ConnectionRefused);
        let err = race(Vec::new(), CONNECT_STAGGER).await.unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::NotFound);
    }

    #[test]
    fn parses_a_target_with_an_ipv6_host() {
        let uri: Uri = "/s/cnsa2/%5B%3A%3A1%5D/9090/api/v1/x?y=1".parse().unwrap();
        let (target, path) = Target::parse(&uri, "s").unwrap();
        assert_eq!(target.authority(), "[::1]:9090");
        assert_eq!(target.bare_host(), "::1");
        assert_eq!(target.mode, Mode::Cnsa2);
        assert_eq!(path, "/api/v1/x?y=1");
    }

    #[test]
    fn parses_a_target_with_an_accepted_ca() {
        let ca = Authority::new().fingerprint();
        let uri: Uri = format!("/s/ca={ca}/core.lan/9090/api/v1/x?y=1")
            .parse()
            .unwrap();
        let (target, path) = Target::parse(&uri, "s").unwrap();
        assert_eq!(target.authority(), "core.lan:9090");
        assert_eq!(target.mode, Mode::Ca(ca));
        assert_eq!(path, "/api/v1/x?y=1");
    }

    #[test]
    fn rejects_a_target_without_a_valid_secret_mode_host_or_port() {
        for uri in [
            "/s",
            "/s/cnsa2",
            "/s/cnsa2/localhost",
            "/s/cnsa2/localhost/0/a",
            "/s/cnsa2/localhost/port/a",
            "/s/cnsa2/bad%20host/9090/a",
            "/t/cnsa2/localhost/9090/a",
            "/ss/cnsa2/localhost/9090/a",
            "/s/localhost/9090/a",
            "/s/other/localhost/9090/a",
            "/s/ca=/localhost/9090/a",
            "/s/ca=00ff/localhost/9090/a",
            "/s/ca=00ff",
        ] {
            let uri: Uri = uri.parse().unwrap();
            assert!(Target::parse(&uri, "s").is_none(), "{uri}");
        }
    }

    #[tokio::test]
    async fn gives_the_updater_client_the_cnsa_2_algorithms() {
        let core = start_core(cnsa2_core()).await;
        let provider = Arc::new(cnsa2_provider());
        let config = config_with(provider.clone(), verifier(CA, &provider)).unwrap();
        let client = reqwest::Client::builder()
            .tls_backend_preconfigured(config)
            .build()
            .unwrap();
        let url = format!(
            "https://{CORE_HOST}:{}/console/update/latest.json",
            core.port
        );
        let res = client.get(url).send().await.unwrap();
        assert_eq!(res.headers()["x-group"], "MLKEM1024");
        assert_eq!(res.headers()["x-suite"], "TLS13_AES_256_GCM_SHA384");
    }

    #[test]
    fn reads_the_extra_ca_file() {
        let dir = tempfile::tempdir().unwrap();
        let ca = dir.path().join("ca.pem");
        std::fs::write(&ca, CA).unwrap();
        assert!(config(Some(ca.as_os_str())).is_ok());
        assert!(config(None).is_ok());
        let err = config(Some(dir.path().join("missing.pem").as_os_str())).unwrap_err();
        assert!(err.to_string().contains("missing.pem"), "{err}");
        assert!(err.to_string().contains(CA_CERT_VAR), "{err}");
    }

    #[test]
    fn fails_on_a_ca_file_with_no_certificate() {
        let dir = tempfile::tempdir().unwrap();
        let key = "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n";
        let files: [(&str, &[u8]); 3] = [
            ("empty.pem", b""),
            ("key.pem", key.as_bytes()),
            ("ca.der", &[0x30, 0x82, 0x01, 0x0a, 0x02, 0x82]),
        ];
        for (name, contents) in files {
            let ca = dir.path().join(name);
            std::fs::write(&ca, contents).unwrap();
            let err = config(Some(ca.as_os_str())).unwrap_err();
            assert_eq!(err.kind(), io::ErrorKind::InvalidData, "{name}: {err}");
            assert_eq!(
                err.to_string(),
                format!(
                    "{}, which {CA_CERT_VAR} names, holds no PEM certificate",
                    ca.display()
                )
            );
            assert_eq!(
                error_value(&err),
                serde_json::json!({
                    "kind": "no_certificate",
                    "path": ca.display().to_string(),
                    "variable": CA_CERT_VAR,
                })
            );
        }
    }

    #[test]
    fn describes_a_missing_ca_file() {
        let dir = tempfile::tempdir().unwrap();
        let ca = dir.path().join("missing.pem");
        let err = config(Some(ca.as_os_str())).unwrap_err();
        let value = error_value(&err);
        assert_eq!(value["kind"], "missing");
        assert_eq!(value["path"], ca.display().to_string());
        assert_eq!(value["variable"], CA_CERT_VAR);
        assert!(!value["error"].as_str().unwrap().is_empty(), "{value}");
    }

    #[test]
    fn describes_a_ca_file_that_it_cannot_read_without_the_system_number() {
        let err = |io_kind, cause: &str| {
            let (kind, path) = (CaErrorKind::Unreadable, PathBuf::from("ca.pem"));
            let cause = Some(cause.to_string());
            error_value(&io::Error::new(io_kind, CaError { kind, path, cause }))
        };
        let kind = io::ErrorKind::PermissionDenied;
        let unix = err(kind, "Permission denied (os error 13)");
        assert_eq!(unix["error"], "Permission denied");
        let windows = err(kind, "Access is denied. (os error 5)");
        assert_eq!(windows["error"], "Access is denied.");
    }

    #[tokio::test]
    async fn describes_a_module_file_that_it_cannot_write() {
        let (proxy, _) = start(None, None).unwrap();
        let openssl = Background::run(|| {
            let denied = io::Error::from_raw_os_error(5);
            Err(failure::on_file("write to", Path::new("/data/fips.so"))(
                denied,
            ))
        });
        let value = failure(&proxy.connectors(&openssl)).await.unwrap();
        let reason = failure::text(&io::Error::from_raw_os_error(5));
        assert!(!reason.contains("os error"), "{reason}");
        assert_eq!(
            value,
            serde_json::json!({
                "kind": "file",
                "step": "write to",
                "path": "/data/fips.so",
                "error": reason,
            })
        );
    }

    #[test]
    fn describes_a_damaged_ca_file() {
        let dir = tempfile::tempdir().unwrap();
        let ca = dir.path().join("damaged.pem");
        std::fs::write(&ca, "-----BEGIN CERTIFICATE-----\n!!!!\n").unwrap();
        let err = config(Some(ca.as_os_str())).unwrap_err();
        let value = error_value(&err);
        assert_eq!(value["kind"], "unreadable", "{value}");
        assert_eq!(value["path"], ca.display().to_string());
        assert!(value["error"].is_string(), "{value}");
    }

    #[test]
    fn describes_another_start_error() {
        let err = io::Error::other("address in use");
        assert_eq!(
            error_value(&err),
            serde_json::json!({ "kind": "other", "error": "address in use" })
        );
    }

    #[test]
    fn fails_to_start_with_a_ca_file_with_no_certificate() {
        let dir = tempfile::tempdir().unwrap();
        let ca = dir.path().join("empty.pem");
        std::fs::write(&ca, "").unwrap();
        let err = start(None, Some(ca.as_os_str())).err().unwrap();
        assert!(
            err.to_string().contains("holds no PEM certificate"),
            "{err}"
        );
    }

    #[test]
    fn sets_a_read_only_global_to_the_url() {
        assert_eq!(
            script(GLOBAL, "http://127.0.0.1:1/a\"b".into()),
            "Object.defineProperty(window, \"__SYNNAX_TLS_PROXY__\", \
             { value: \"http://127.0.0.1:1/a\\\"b\" });"
        );
    }

    #[test]
    fn sets_a_read_only_global_to_the_start_error() {
        assert_eq!(
            script(
                ERROR_GLOBAL,
                serde_json::json!({ "kind": "other", "error": "a\"b" })
            ),
            "Object.defineProperty(window, \"__SYNNAX_TLS_PROXY_ERROR__\", \
             { value: {\"error\":\"a\\\"b\",\"kind\":\"other\"} });"
        );
    }

    #[test]
    fn builds_an_app_with_the_plugin() {
        use tauri::test::{mock_builder, mock_context, noop_assets};
        let dir = tempfile::tempdir().unwrap();
        let missing = dir.path().join("missing.pem");
        for started in [start(None, None), start(None, Some(missing.as_os_str()))] {
            let app = mock_builder()
                .plugin(plugin(&started))
                .build(mock_context(noop_assets()));
            assert!(app.is_ok());
        }
    }

    #[test]
    fn treats_an_empty_ca_variable_as_unset() {
        assert_eq!(ca_path(None), None);
        assert_eq!(ca_path(Some(OsStr::new(""))), None);
        assert_eq!(ca_path(Some(OsStr::new(" \n\t"))), None);
        assert_eq!(
            ca_path(Some(OsStr::new(" /etc/ca.pem\n"))),
            Some(PathBuf::from("/etc/ca.pem"))
        );
    }

    #[test]
    fn starts_a_proxy_with_an_empty_ca_variable() {
        let (_, url) = start(None, Some(OsStr::new("  "))).unwrap();
        assert!(url.starts_with("http://127.0.0.1:"));
    }

    #[test]
    fn fails_to_start_with_a_missing_ca_file() {
        let dir = tempfile::tempdir().unwrap();
        let missing = dir.path().join("missing.pem");
        let err = start(None, Some(missing.as_os_str())).err().unwrap();
        assert!(err.to_string().contains("missing.pem"), "{err}");
    }

    #[test]
    fn offers_only_the_cnsa_2_algorithms() {
        let provider = cnsa2_provider();
        let groups: Vec<_> = provider.kx_groups.iter().map(|g| g.name()).collect();
        let suites: Vec<_> = provider.cipher_suites.iter().map(|s| s.suite()).collect();
        assert_eq!(groups, [rustls::NamedGroup::MLKEM1024]);
        assert_eq!(suites, [rustls::CipherSuite::TLS13_AES_256_GCM_SHA384]);
    }
}
