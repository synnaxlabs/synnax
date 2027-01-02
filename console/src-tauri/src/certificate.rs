// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The certificate of a Core that a person trusts by its code, with no change to the
//! trust store of the operating system.
//!
//! A Core that makes its own certificate sends the CA that signed it. [`inspect`] reads
//! what a Core sends, so a person can compare the code of that CA with the code that the
//! Core shows. [`config`] then gives a TLS configuration that trusts that CA alone.

use std::fmt;
use std::io;
use std::str::FromStr;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use openssl::hash::{MessageDigest, hash};
use rustls::client::WebPkiServerVerifier;
use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::crypto::{CryptoProvider, verify_tls12_signature, verify_tls13_signature};
use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
use rustls::{
    CertificateError, ClientConfig, DigitallySignedStruct, Error, RootCertStore, SignatureScheme,
};
use rustls_platform_verifier::Verifier;
use tokio_rustls::TlsConnector;

use crate::crypto::default_provider;
use crate::tls_proxy;

/// How long a Core has to send its certificate.
const HANDSHAKE_TIMEOUT: Duration = Duration::from_secs(10);

const FINGERPRINT_LENGTH: usize = 32;

/// The SHA-256 of a CA certificate. Its text is 64 hexadecimal digits.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Fingerprint([u8; FINGERPRINT_LENGTH]);

impl Fingerprint {
    fn of(certificate: &CertificateDer<'_>) -> Self {
        let digest = hash(MessageDigest::sha256(), certificate).expect("OpenSSL has SHA-256");
        let mut bytes = [0; FINGERPRINT_LENGTH];
        bytes.copy_from_slice(&digest);
        Self(bytes)
    }
}

impl FromStr for Fingerprint {
    type Err = io::Error;

    fn from_str(text: &str) -> io::Result<Self> {
        let nibbles: Option<Vec<u8>> = text
            .chars()
            .map(|c| c.to_digit(16).and_then(|digit| u8::try_from(digit).ok()))
            .collect();
        nibbles
            .filter(|nibbles| nibbles.len() == 2 * FINGERPRINT_LENGTH)
            .map(|nibbles| {
                let mut hash = [0; FINGERPRINT_LENGTH];
                for (byte, [high, low]) in hash.iter_mut().zip(nibbles.as_chunks::<2>().0) {
                    *byte = high << 4 | low;
                }
                Self(hash)
            })
            .ok_or_else(|| {
                io::Error::new(
                    io::ErrorKind::InvalidInput,
                    format!("{text:?} is not a SHA-256 in hexadecimal"),
                )
            })
    }
}

impl fmt::Display for Fingerprint {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.iter().try_for_each(|byte| write!(f, "{byte:02x}"))
    }
}

/// Returns a TLS 1.3 client configuration with the default algorithms. It trusts only
/// the CA with the fingerprint, and takes that CA from the certificates that the Core
/// sends. A Core that does not send it is refused.
pub fn config(ca: Fingerprint) -> io::Result<ClientConfig> {
    let provider = Arc::new(default_provider());
    let verifier = Accepted {
        ca,
        provider: provider.clone(),
    };
    tls_proxy::config_with(provider, Arc::new(verifier)).map_err(io::Error::other)
}

/// Trusts a certificate that the CA with the fingerprint signed for the host.
#[derive(Debug)]
struct Accepted {
    ca: Fingerprint,
    provider: Arc<CryptoProvider>,
}

impl ServerCertVerifier for Accepted {
    fn verify_server_cert(
        &self,
        end_entity: &CertificateDer<'_>,
        intermediates: &[CertificateDer<'_>],
        server_name: &ServerName<'_>,
        ocsp_response: &[u8],
        now: UnixTime,
    ) -> Result<ServerCertVerified, Error> {
        let ca = intermediates
            .iter()
            .find(|certificate| Fingerprint::of(certificate) == self.ca)
            .ok_or(Error::InvalidCertificate(CertificateError::UnknownIssuer))?;
        let mut roots = RootCertStore::empty();
        roots.add(ca.clone())?;
        WebPkiServerVerifier::builder_with_provider(Arc::new(roots), self.provider.clone())
            .build()
            .map_err(|e| Error::General(e.to_string()))?
            .verify_server_cert(end_entity, intermediates, server_name, ocsp_response, now)
    }

    fn verify_tls12_signature(
        &self,
        message: &[u8],
        cert: &CertificateDer<'_>,
        dss: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        let algorithms = &self.provider.signature_verification_algorithms;
        verify_tls12_signature(message, cert, dss, algorithms)
    }

    fn verify_tls13_signature(
        &self,
        message: &[u8],
        cert: &CertificateDer<'_>,
        dss: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        let algorithms = &self.provider.signature_verification_algorithms;
        verify_tls13_signature(message, cert, dss, algorithms)
    }

    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        self.provider
            .signature_verification_algorithms
            .supported_schemes()
    }
}

/// What the certificate of a Core means for a connection to it.
#[derive(Debug, PartialEq, Eq, serde::Serialize)]
#[serde(tag = "state", rename_all = "snake_case")]
pub enum Verdict {
    /// The operating system trusts it, or the CA that a person accepted signed it.
    Trusted,
    /// Only a person can say if its CA is the one of the Core. ca is the SHA-256 of
    /// that CA in hexadecimal.
    Unknown {
        ca: String,
    },
    /// The Core does not send the CA that a person accepted.
    Changed,
    /// The operating system does not trust it, and the Core does not send its CA.
    NoCa,
    Expired,
    NotYetValid,
    /// It is for another name or address than the one of the connection.
    WrongHost,
    Revoked,
    /// It has another problem.
    Invalid {
        error: String,
    },
}

impl Verdict {
    /// Returns the verdict for a certificate that a verifier refused with the error.
    fn refused(error: &Error) -> Self {
        use CertificateError as Reason;
        let Error::InvalidCertificate(reason) = error else {
            return Self::Invalid {
                error: error.to_string(),
            };
        };
        match reason {
            Reason::UnknownIssuer => Self::NoCa,
            Reason::Expired | Reason::ExpiredContext { .. } => Self::Expired,
            Reason::NotValidYet | Reason::NotValidYetContext { .. } => Self::NotYetValid,
            Reason::NotValidForName | Reason::NotValidForNameContext { .. } => Self::WrongHost,
            Reason::Revoked => Self::Revoked,
            _ => Self::Invalid {
                error: error.to_string(),
            },
        }
    }
}

/// The certificates that a Core sends: its own, then the ones that signed it.
#[derive(Clone, Debug)]
struct Chain {
    leaf: CertificateDer<'static>,
    issuers: Vec<CertificateDer<'static>>,
}

impl Chain {
    fn judge(&self, host: &ServerName<'_>, accepted: Option<Fingerprint>) -> io::Result<Verdict> {
        let provider = Arc::new(default_provider());
        let now = UnixTime::now();
        let check = |verifier: &dyn ServerCertVerifier| {
            verifier.verify_server_cert(&self.leaf, &self.issuers, host, &[], now)
        };
        if let Some(ca) = accepted {
            if !self.issuers.iter().any(|c| Fingerprint::of(c) == ca) {
                return Ok(Verdict::Changed);
            }
            return Ok(match check(&Accepted { ca, provider }) {
                Ok(_) => Verdict::Trusted,
                Err(e) => Verdict::refused(&e),
            });
        }
        let system = Verifier::new_with_extra_roots(Vec::new(), provider.clone())
            .map_err(io::Error::other)?;
        let refusal = match check(&system) {
            Ok(_) => return Ok(Verdict::Trusted),
            Err(e) => Verdict::refused(&e),
        };
        if refusal == Verdict::Revoked {
            return Ok(refusal);
        }
        let Some(ca) = self.issuers.last().map(Fingerprint::of) else {
            // Each system has its own words for an issuer that it does not know.
            return Ok(match refusal {
                Verdict::Invalid { .. } => Verdict::NoCa,
                refusal => refusal,
            });
        };
        Ok(match check(&Accepted { ca, provider }) {
            Ok(_) => Verdict::Unknown { ca: ca.to_string() },
            Err(e) => Verdict::refused(&e),
        })
    }
}

/// Keeps the certificates that a Core sends and refuses them, so the handshake ends
/// before anything else goes out.
#[derive(Debug)]
struct Reader {
    chain: Mutex<Option<Chain>>,
    provider: Arc<CryptoProvider>,
}

impl ServerCertVerifier for Reader {
    fn verify_server_cert(
        &self,
        end_entity: &CertificateDer<'_>,
        intermediates: &[CertificateDer<'_>],
        _: &ServerName<'_>,
        _: &[u8],
        _: UnixTime,
    ) -> Result<ServerCertVerified, Error> {
        let chain = Chain {
            leaf: end_entity.clone().into_owned(),
            issuers: intermediates
                .iter()
                .map(|certificate| certificate.clone().into_owned())
                .collect(),
        };
        if let Ok(mut seen) = self.chain.lock() {
            *seen = Some(chain);
        }
        Err(Error::General("the certificate is only read".into()))
    }

    fn verify_tls12_signature(
        &self,
        _: &[u8],
        _: &CertificateDer<'_>,
        _: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        Err(Error::General("the certificate is only read".into()))
    }

    fn verify_tls13_signature(
        &self,
        _: &[u8],
        _: &CertificateDer<'_>,
        _: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        Err(Error::General("the certificate is only read".into()))
    }

    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        self.provider
            .signature_verification_algorithms
            .supported_schemes()
    }
}

/// Reads the certificates that the Core at the address sends. It sends nothing but the
/// start of a TLS handshake.
async fn read(host: &str, port: u16, name: ServerName<'static>) -> io::Result<Chain> {
    let provider = Arc::new(default_provider());
    let reader = Arc::new(Reader {
        chain: Mutex::new(None),
        provider: provider.clone(),
    });
    let config = tls_proxy::config_with(provider, reader.clone()).map_err(io::Error::other)?;
    let tcp = tls_proxy::connect(host, port).await?;
    let handshake = TlsConnector::from(Arc::new(config)).connect(name, tcp);
    let ended = tokio::time::timeout(HANDSHAKE_TIMEOUT, handshake)
        .await
        .map_err(|_| io::Error::new(io::ErrorKind::TimedOut, "no certificate came"))?;
    let chain = reader.chain.lock().ok().and_then(|mut seen| seen.take());
    chain.ok_or_else(|| {
        ended
            .err()
            .unwrap_or_else(|| io::Error::other("the Core sent no certificate"))
    })
}

/// Returns what the certificate of the Core at the address means for a connection to it.
/// `accepted` is the CA that a person accepted for the Core. It then decides alone, and
/// the operating system has no say. The answer is for a person to read: each connection
/// checks the certificate again. Fails when the Core cannot be reached or does not use
/// TLS.
pub async fn inspect(host: &str, port: u16, accepted: Option<Fingerprint>) -> io::Result<Verdict> {
    let host = tls_proxy::bare_host(host);
    let name = ServerName::try_from(host.to_string()).map_err(io::Error::other)?;
    let chain = read(host, port, name.clone()).await?;
    // The operating system can ask the network if a certificate is revoked.
    tokio::task::spawn_blocking(move || chain.judge(&name, accepted))
        .await
        .map_err(io::Error::other)?
}

#[cfg(test)]
pub(crate) mod testutil {
    use rcgen::{
        BasicConstraints, CertificateParams, DnType, ExtendedKeyUsagePurpose, IsCa, Issuer,
        KeyPair, PKCS_ECDSA_P256_SHA256, SignatureAlgorithm, date_time_ymd,
    };
    use rustls::pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer};

    use super::Fingerprint;

    /// The certificates that a test Core sends, and the key of the first one.
    pub(crate) struct Identity {
        pub(crate) chain: Vec<CertificateDer<'static>>,
        pub(crate) key: PrivateKeyDer<'static>,
    }

    /// The CA of a test Core. Each one has the same name, as each Core gives its own.
    pub(crate) struct Authority {
        pub(crate) certificate: CertificateDer<'static>,
        /// Its certificate, then the ones of the CAs above it.
        path: Vec<CertificateDer<'static>>,
        issuer: Issuer<'static, KeyPair>,
        algorithm: &'static SignatureAlgorithm,
    }

    impl Authority {
        pub(crate) fn new() -> Self {
            Self::with(&PKCS_ECDSA_P256_SHA256)
        }

        /// Makes a CA that signs with the algorithm, for hosts with keys of the same one.
        pub(crate) fn with(algorithm: &'static SignatureAlgorithm) -> Self {
            let key = KeyPair::generate_for(algorithm).unwrap();
            let params = Self::params();
            let certificate = params.self_signed(&key).unwrap().der().clone();
            Self {
                path: vec![certificate.clone()],
                certificate,
                issuer: Issuer::new(params, key),
                algorithm,
            }
        }

        /// Makes a CA that this one signs, as with does.
        pub(crate) fn intermediate(&self, algorithm: &'static SignatureAlgorithm) -> Self {
            let key = KeyPair::generate_for(algorithm).unwrap();
            let mut params = CertificateParams::default();
            params.is_ca = IsCa::Ca(BasicConstraints::Constrained(0));
            params
                .distinguished_name
                .push(DnType::CommonName, "Synnax spec intermediate CA");
            let signed = params.signed_by(&key, &self.issuer).unwrap();
            let certificate = signed.der().clone();
            let mut path = vec![certificate.clone()];
            path.extend(self.path.iter().cloned());
            Self {
                certificate,
                path,
                issuer: Issuer::new(params, key),
                algorithm,
            }
        }

        fn params() -> CertificateParams {
            let mut params = CertificateParams::default();
            params.is_ca = IsCa::Ca(BasicConstraints::Constrained(1));
            params.use_authority_key_identifier_extension = true;
            params
                .distinguished_name
                .push(DnType::CommonName, "Synnax spec CA");
            params
        }

        /// Signs the key of next, the CA that replaces this one. It needs only what
        /// next makes public.
        pub(crate) fn cross_sign(&self, next: &Self) -> CertificateDer<'static> {
            let params = Self::params();
            let cross = params.signed_by(next.issuer.key(), &self.issuer).unwrap();
            cross.der().clone()
        }

        pub(crate) fn fingerprint(&self) -> Fingerprint {
            Fingerprint::of(&self.certificate)
        }

        /// Makes the keys of its hosts with the algorithm.
        pub(crate) fn with_host_keys(self, algorithm: &'static SignatureAlgorithm) -> Self {
            Self { algorithm, ..self }
        }

        /// Signs a certificate for the hosts that is valid in the years between first
        /// and last. The identity sends the CA with it, as a Core does.
        pub(crate) fn sign_for(&self, hosts: &[&str], first: i32, last: i32) -> Identity {
            self.sign_with(hosts, first, last, ExtendedKeyUsagePurpose::ServerAuth)
        }

        /// Signs a certificate as sign_for does, for the usage.
        pub(crate) fn sign_with(
            &self,
            hosts: &[&str],
            first: i32,
            last: i32,
            usage: ExtendedKeyUsagePurpose,
        ) -> Identity {
            let key = KeyPair::generate_for(self.algorithm).unwrap();
            let names: Vec<String> = hosts.iter().map(ToString::to_string).collect();
            let mut params = CertificateParams::new(names).unwrap();
            params.not_before = date_time_ymd(first, 1, 1);
            params.not_after = date_time_ymd(last, 1, 1);
            params.extended_key_usages = vec![usage];
            let leaf = params.signed_by(&key, &self.issuer).unwrap().der().clone();
            let mut chain = vec![leaf];
            chain.extend(self.path.iter().cloned());
            Identity {
                chain,
                key: PrivatePkcs8KeyDer::from(key.serialize_der()).into(),
            }
        }

        /// Signs a certificate for 127.0.0.1 that is valid now.
        pub(crate) fn sign(&self) -> Identity {
            self.sign_for(&["127.0.0.1"], 2020, 2120)
        }
    }
}

#[cfg(test)]
mod tests {
    use std::net::Ipv4Addr;
    use std::sync::atomic::{AtomicUsize, Ordering};

    use rustls::ServerConfig;
    use rustls::crypto::aws_lc_rs;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;
    use tokio_rustls::TlsAcceptor;

    use rcgen::{PKCS_ML_DSA_44, PKCS_ML_DSA_65, PKCS_ML_DSA_87};

    use super::testutil::{Authority, Identity};
    use super::*;

    const HOST: &str = "127.0.0.1";

    /// Starts a server with the identity. Returns its port and the count of the
    /// handshakes that a client finished.
    async fn serve(Identity { chain, key }: Identity) -> (u16, Arc<AtomicUsize>) {
        let config = ServerConfig::builder_with_provider(Arc::new(aws_lc_rs::default_provider()))
            .with_protocol_versions(&[&rustls::version::TLS13])
            .unwrap()
            .with_no_client_auth()
            .with_single_cert(chain, key)
            .unwrap();
        let acceptor = TlsAcceptor::from(Arc::new(config));
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let port = listener.local_addr().unwrap().port();
        let finished = Arc::new(AtomicUsize::new(0));
        let count = finished.clone();
        tokio::spawn(async move {
            loop {
                let (tcp, _) = listener.accept().await.unwrap();
                if acceptor.accept(tcp).await.is_ok() {
                    count.fetch_add(1, Ordering::SeqCst);
                }
            }
        });
        (port, finished)
    }

    async fn verdict(identity: Identity, accepted: Option<Fingerprint>) -> Verdict {
        let (port, finished) = serve(identity).await;
        let verdict = inspect(HOST, port, accepted).await.unwrap();
        assert_eq!(finished.load(Ordering::SeqCst), 0);
        verdict
    }

    #[tokio::test]
    async fn gives_the_ca_that_a_core_sends_for_a_person_to_compare() {
        let ca = Authority::new();
        assert_eq!(
            verdict(ca.sign(), None).await,
            Verdict::Unknown {
                ca: ca.fingerprint().to_string()
            }
        );
    }

    #[tokio::test]
    async fn trusts_the_ca_that_a_person_accepted() {
        let ca = Authority::new();
        let accepted = Some(ca.fingerprint());
        assert_eq!(verdict(ca.sign(), accepted).await, Verdict::Trusted);
    }

    #[tokio::test]
    async fn reads_the_ml_dsa_certificates_that_a_core_makes() {
        for algorithm in [&PKCS_ML_DSA_44, &PKCS_ML_DSA_65, &PKCS_ML_DSA_87] {
            let ca = Authority::with(algorithm);
            let accepted = Some(ca.fingerprint());
            assert_eq!(verdict(ca.sign(), accepted).await, Verdict::Trusted);
        }
    }

    #[tokio::test]
    async fn says_that_the_ca_changed() {
        let accepted = Some(Authority::new().fingerprint());
        assert_eq!(
            verdict(Authority::new().sign(), accepted).await,
            Verdict::Changed
        );
    }

    #[tokio::test]
    async fn trusts_a_replaced_ca_that_the_accepted_one_signed() {
        let (old, new) = (Authority::new(), Authority::new());
        let identity = || {
            let mut identity = new.sign();
            identity.chain = vec![
                identity.chain[0].clone(),
                old.cross_sign(&new),
                old.certificate.clone(),
                new.certificate.clone(),
            ];
            identity
        };
        for accepted in [old.fingerprint(), new.fingerprint()] {
            assert_eq!(verdict(identity(), Some(accepted)).await, Verdict::Trusted);
        }
        let ca = new.fingerprint().to_string();
        assert_eq!(verdict(identity(), None).await, Verdict::Unknown { ca });
    }

    #[tokio::test]
    async fn refuses_a_replaced_ca_that_the_accepted_one_did_not_sign() {
        let (old, new) = (Authority::new(), Authority::new());
        let mut identity = new.sign();
        identity.chain.insert(1, old.certificate.clone());
        let verdict = verdict(identity, Some(old.fingerprint())).await;
        assert!(
            matches!(verdict, Verdict::NoCa | Verdict::Invalid { .. }),
            "{verdict:?}"
        );
    }

    #[tokio::test]
    async fn needs_the_ca_in_what_the_core_sends() {
        let ca = Authority::new();
        let leaf_only = || {
            let mut identity = ca.sign();
            identity.chain.truncate(1);
            identity
        };
        assert_eq!(verdict(leaf_only(), None).await, Verdict::NoCa);
        assert_eq!(
            verdict(leaf_only(), Some(ca.fingerprint())).await,
            Verdict::Changed
        );
    }

    #[tokio::test]
    async fn offers_no_ca_that_did_not_sign_the_certificate() {
        let (signer, other) = (Authority::new(), Authority::new());
        let mut identity = signer.sign();
        identity.chain[1] = other.certificate.clone();
        let verdict = verdict(identity, None).await;
        assert!(
            matches!(verdict, Verdict::NoCa | Verdict::Invalid { .. }),
            "{verdict:?}"
        );
    }

    #[tokio::test]
    async fn checks_the_dates_and_the_host_of_a_certificate() {
        let ca = Authority::new();
        for (hosts, first, last, want) in [
            (HOST, 2020, 2021, Verdict::Expired),
            (HOST, 2110, 2120, Verdict::NotYetValid),
            ("10.0.0.5", 2020, 2120, Verdict::WrongHost),
            ("localhost", 2020, 2120, Verdict::WrongHost),
        ] {
            for accepted in [None, Some(ca.fingerprint())] {
                let identity = ca.sign_for(&[hosts], first, last);
                assert_eq!(verdict(identity, accepted).await, want, "{accepted:?}");
            }
        }
    }

    #[tokio::test]
    async fn fails_when_the_core_does_not_use_tls() {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let port = listener.local_addr().unwrap().port();
        tokio::spawn(async move {
            let (mut tcp, _) = listener.accept().await.unwrap();
            let _ = tcp.read(&mut [0; 1024]).await.unwrap();
            tcp.write_all(b"HTTP/1.1 400 Bad Request\r\n\r\n")
                .await
                .unwrap();
            // Windows resets a connection that closes with unread bytes.
            let _ = tokio::io::copy(&mut tcp, &mut tokio::io::sink()).await;
        });
        let err = inspect(HOST, port, None).await.unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::InvalidData, "{err}");
    }

    #[tokio::test]
    async fn fails_for_a_host_that_is_no_name() {
        assert!(inspect("bad host", 9090, None).await.is_err());
    }

    #[test]
    fn reads_and_writes_a_fingerprint_in_hexadecimal() {
        let text = "00ff".repeat(16);
        assert_eq!(text.parse::<Fingerprint>().unwrap().to_string(), text);
        for wrong in [
            "",
            "00",
            &"0g".repeat(32),
            &"+f".repeat(32),
            &"00".repeat(33),
        ] {
            let err = wrong.parse::<Fingerprint>().unwrap_err();
            assert_eq!(err.kind(), io::ErrorKind::InvalidInput);
        }
    }

    #[test]
    fn says_each_verdict_in_the_words_that_the_console_reads() {
        for (verdict, want) in [
            (Verdict::Trusted, serde_json::json!({ "state": "trusted" })),
            (
                Verdict::Unknown { ca: "ab".into() },
                serde_json::json!({ "state": "unknown", "ca": "ab" }),
            ),
            (Verdict::Changed, serde_json::json!({ "state": "changed" })),
            (Verdict::NoCa, serde_json::json!({ "state": "no_ca" })),
            (Verdict::Expired, serde_json::json!({ "state": "expired" })),
            (
                Verdict::NotYetValid,
                serde_json::json!({ "state": "not_yet_valid" }),
            ),
            (
                Verdict::WrongHost,
                serde_json::json!({ "state": "wrong_host" }),
            ),
            (Verdict::Revoked, serde_json::json!({ "state": "revoked" })),
            (
                Verdict::Invalid { error: "e".into() },
                serde_json::json!({ "state": "invalid", "error": "e" }),
            ),
        ] {
            assert_eq!(serde_json::to_value(&verdict).unwrap(), want);
        }
    }
}
