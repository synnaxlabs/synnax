// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package host

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"

	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/utils/ioutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/crypto/ssh"
)

// ErrHostKey is returned when the host has another key than the one it must have.
var ErrHostKey = errors.New("the host has another key")

// Key is an SSH key pair of the client and the key of the host.
type Key struct {
	// Private is the private key of the client, in the PEM form of OpenSSH.
	Private []byte
	// Host is the public key that the host must have, in the form of a line in
	// authorized_keys.
	Host string
}

// ParseHostKey returns the one public key in line, which has the form of a line in
// authorized_keys. It returns a validation error when line holds no key, or more.
func ParseHostKey(line string) (ssh.PublicKey, error) {
	key, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"must be a public key, such as \"ssh-ed25519 AAAA...\"",
		)
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return nil, errors.Wrap(validate.ErrValidation, "must hold one public key")
	}
	return key, nil
}

// OpenSSH opens a session with the repository at the address repository, over a
// connection of d. It fails with ErrSilent when the host is silent for too long.
func OpenSSH(
	ctx context.Context,
	repository *url.URL,
	key Key,
	d Dialer,
) (*Session, error) {
	p, err := openSSH(ctx, repository, key, d, transport.UploadPackServiceName)
	if err != nil {
		return nil, err
	}
	return newSession(ctx, p)
}

// OpenSSHPush is OpenSSH for a push.
func OpenSSHPush(
	ctx context.Context,
	repository *url.URL,
	key Key,
	d Dialer,
) (*PushSession, error) {
	p, err := openSSH(ctx, repository, key, d, transport.ReceivePackServiceName)
	if err != nil {
		return nil, err
	}
	return newPushSession(ctx, p)
}

// openSSH starts the command service on the repository.
func openSSH(
	ctx context.Context,
	repository *url.URL,
	key Key,
	d Dialer,
	service string,
) (*sshProtocol, error) {
	hostKey, err := ParseHostKey(key.Host)
	if err != nil {
		return nil, validate.PathedError(err, "host_key")
	}
	signer, err := ssh.ParsePrivateKey(key.Private)
	if err != nil {
		return nil, errors.Wrapf(ErrCredential, "cannot read the private key: %s", err)
	}
	port := repository.Port()
	if port == "" {
		port = "22"
	}
	address := net.JoinHostPort(repository.Hostname(), port)
	c, err := d.dial(ctx, address)
	if err != nil {
		return nil, explain(ctx, err)
	}
	p := &sshProtocol{conn: c}
	p.release = context.AfterFunc(ctx, p.end)
	command := service + " " + quote(repository.Path)
	user := repository.User.Username()
	if err := p.start(address, user, command, signer, hostKey); err != nil {
		return nil, errors.Combine(explain(ctx, err), p.Close())
	}
	return p, nil
}

// sshProtocol runs a command of Git on the host over one SSH connection.
type sshProtocol struct {
	conn    *conn
	stdin   io.WriteCloser
	stdout  io.Reader
	stderr  io.Reader
	release func() bool
	once    sync.Once
	err     error
}

var (
	_ protocol = (*sshProtocol)(nil)
	_ receiver = (*sshProtocol)(nil)
)

// start logs in as user and starts command on the host.
func (p *sshProtocol) start(
	address, user, command string,
	signer ssh.Signer,
	hostKey ssh.PublicKey,
) error {
	trusted := false
	sc, channels, requests, err := ssh.NewClientConn(p.conn, address, &ssh.ClientConfig{
		User:              user,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyAlgorithms: hostKeyAlgorithms(hostKey),
		HostKeyCallback: func(_ string, _ net.Addr, got ssh.PublicKey) error {
			if !bytes.Equal(got.Marshal(), hostKey.Marshal()) {
				return errors.Wrap(ErrHostKey, ssh.FingerprintSHA256(got))
			}
			trusted = true
			return nil
		},
	})
	if err != nil {
		if _, ok := errors.AsType[net.Error](err); ok || !trusted {
			return err
		}
		return errors.Wrap(ErrCredential, err.Error())
	}
	session, err := ssh.NewClient(sc, channels, requests).NewSession()
	if err != nil {
		return p.conn.cause(err)
	}
	if p.stdin, err = session.StdinPipe(); err != nil {
		return err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	p.stdout = output{Reader: stdout, conn: p.conn}
	if p.stderr, err = session.StderrPipe(); err != nil {
		return err
	}
	if err := session.Start(command); err != nil {
		return p.conn.cause(err)
	}
	return nil
}

// output is what the command prints. It ends with the cause of a failed connection.
type output struct {
	io.Reader
	conn *conn
}

func (o output) Read(b []byte) (int, error) {
	n, err := o.Reader.Read(b)
	if err == nil {
		return n, nil
	}
	return n, o.conn.cause(err)
}

// hostKeyAlgorithms returns the algorithms that sign with key, so a host with several
// keys shows this one.
func hostKeyAlgorithms(key ssh.PublicKey) []string {
	if key.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{key.Type()}
}

// quote returns s as one word of a POSIX shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// AdvertisedReferencesContext implements protocol and receiver.
func (p *sshProtocol) AdvertisedReferencesContext(
	context.Context,
) (*packp.AdvRefs, error) {
	refs := packp.NewAdvRefs()
	err := refs.Decode(p.stdout)
	if errors.Is(err, packp.ErrEmptyInput) {
		return nil, p.refusal()
	}
	if errors.Is(err, packp.ErrEmptyAdvRefs) {
		return nil, transport.ErrEmptyRemoteRepository
	}
	if err != nil {
		return nil, err
	}
	transport.FilterUnsupportedCapabilities(refs.Capabilities)
	return refs, nil
}

// maxRefusal bounds how much of a refusal of the host is read.
const maxRefusal = 1024

// refusal returns the error of a host that ended the command before its branches. That
// is
// almost always because of the repository.
func (p *sshProtocol) refusal() error {
	why, err := p.why()
	if err != nil {
		return err
	}
	return errors.Wrap(ErrRepository, why)
}

// why returns what the host says on stderr, in its own words, on one line. Call it
// after
// the output of the command ended.
func (p *sshProtocol) why() (string, error) {
	why, err := io.ReadAll(io.LimitReader(p.stderr, maxRefusal))
	return strings.Join(strings.Fields(string(why)), " "), err
}

// UploadPack implements protocol.
func (p *sshProtocol) UploadPack(
	_ context.Context,
	req *packp.UploadPackRequest,
) (*packp.UploadPackResponse, error) {
	if err := p.send(func(w io.Writer) error {
		if err := req.UploadRequest.Encode(w); err != nil {
			return err
		}
		if err := req.UploadHaves.Encode(w, false); err != nil {
			return err
		}
		return pktline.NewEncoder(w).EncodeString("done\n")
	}); err != nil {
		return nil, err
	}
	answer, err := p.answer()
	if err != nil {
		return nil, err
	}
	res := packp.NewUploadPackResponse(req)
	if err := res.Decode(io.NopCloser(answer)); err != nil {
		return nil, err
	}
	return res, nil
}

func (p *sshProtocol) receivePack(
	_ context.Context,
	write func(io.Writer) error,
	read func(io.Reader) error,
) error {
	if err := p.send(write); err != nil {
		return err
	}
	answer, err := p.answer()
	if err != nil {
		return err
	}
	return read(io.LimitReader(answer, maxAnswer))
}

// send gives the command what write writes, then ends its input. It returns no error
// when the command ended before that, because the output then says why.
func (p *sshProtocol) send(write func(io.Writer) error) error {
	err := write(p.stdin)
	closed := p.stdin.Close()
	// Only closed tells that the command ended: the errors of go-git hold no cause.
	if errors.Is(closed, io.EOF) {
		return nil
	}
	if err = errors.Combine(err, closed); err != nil {
		return p.conn.cause(err)
	}
	return nil
}

// answer returns the output of the command after a request. It returns an error with
// the
// words of the host when the output is empty.
func (p *sshProtocol) answer() (io.Reader, error) {
	r, err := ioutil.NonEmptyReader(p.stdout)
	if !errors.Is(err, ioutil.ErrEmptyReader) {
		return r, err
	}
	why, err := p.why()
	if err != nil {
		return nil, err
	}
	if why == "" {
		return nil, errors.New("the host ended the command with no answer")
	}
	return nil, errors.Newf("the host ended the command with no answer: %s", why)
}

// end closes the connection once. The SSH library closes one that fails by itself.
func (p *sshProtocol) end() {
	p.once.Do(func() {
		if err := p.conn.Close(); !errors.Is(err, net.ErrClosed) {
			p.err = err
		}
	})
}

// Close implements protocol and receiver.
func (p *sshProtocol) Close() error {
	p.release()
	p.end()
	return p.err
}
