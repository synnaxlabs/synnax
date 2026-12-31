// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"net/url"
	"os/exec"
	"strings"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/crypto/ssh"
)

// NewKeyPair returns a new Ed25519 key pair: the private key as PEM, and the public key
// as a line of authorized_keys.
func NewKeyPair() (private []byte, public string) {
	ginkgo.GinkgoHelper()
	pub, priv := MustSucceed2(ed25519.GenerateKey(rand.Reader))
	block := MustSucceed(ssh.MarshalPrivateKey(priv, ""))
	key := MustSucceed(ssh.NewPublicKey(pub))
	return pem.EncodeToMemory(block), string(ssh.MarshalAuthorizedKey(key))
}

// SSH is a Git server over SSH.
type SSH struct {
	// HostKey is the public key of the server, as a line of authorized_keys.
	HostKey  string
	listener net.Listener
}

// Repository returns the address of the repository on the server.
func (s SSH) Repository() *url.URL {
	return &url.URL{
		Scheme: "ssh",
		User:   url.User("git"),
		Host:   s.listener.Addr().String(),
		Path:   Path,
	}
}

// ServeSSH serves r until the spec ends to a client with the public key client. answer
// gets each command before Git does. It returns whether it answered in place of Git. A
// nil answer leaves each command to Git.
func (r Repository) ServeSSH(
	client string,
	answer func(command string, c ssh.Channel) bool,
) SSH {
	ginkgo.GinkgoHelper()
	allowed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(client))
	gomega.Expect(err).ToNot(gomega.HaveOccurred())
	private, public := NewKeyPair()
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(
			_ ssh.ConnMetadata,
			key ssh.PublicKey,
		) (*ssh.Permissions, error) {
			if !bytes.Equal(key.Marshal(), allowed.Marshal()) {
				return nil, errors.New("unknown key")
			}
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(MustSucceed(ssh.ParsePrivateKey(private)))
	l := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { r.serveSSH(c, cfg, answer) })
		}
	})
	ginkgo.DeferCleanup(func() {
		gomega.Expect(l.Close()).To(gomega.Succeed())
		wg.Wait()
	})
	return SSH{HostKey: public, listener: l}
}

// serveSSH serves one connection. Its errors end the connection, which the client of
// the spec sees.
func (r Repository) serveSSH(
	c net.Conn,
	cfg *ssh.ServerConfig,
	answer func(command string, c ssh.Channel) bool,
) {
	conn, channels, requests, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for ch := range channels {
		channel, requests, err := ch.Accept()
		if err != nil {
			break
		}
		for req := range requests {
			// The payload of an exec request is the length of the command in 4 bytes,
			// then the command.
			if req.Type != "exec" || req.Reply(true, nil) != nil {
				continue
			}
			command := string(req.Payload[4:])
			if answer != nil && answer(command, channel) {
				continue
			}
			status := r.serveCommand(channel, command)
			if _, err := channel.SendRequest("exit-status", false, status); err != nil {
				break
			}
			if channel.Close() != nil {
				break
			}
		}
	}
	if conn.Close() != nil {
		return
	}
}

// serveCommand runs the command of a client, git-upload-pack or git-receive-pack, and
// returns its exit status, encoded.
func (r Repository) serveCommand(channel ssh.Channel, command string) []byte {
	service, path, _ := strings.Cut(command, " ")
	cmd := exec.Command(
		"git", strings.TrimPrefix(service, "git-"), r.root+strings.Trim(path, "'"),
	)
	cmd.Env = gitEnv()
	cmd.Stdout, cmd.Stderr = channel, channel.Stderr()
	failed := []byte{0, 0, 0, 1}
	stdin, err := cmd.StdinPipe()
	if err != nil || cmd.Start() != nil {
		return failed
	}
	// The copy ends when the client closes its side, which can be after the command. So
	// an error says only that the command ended first.
	go func() {
		_, err := io.Copy(stdin, channel)
		if errors.Combine(err, stdin.Close()) != nil {
			return
		}
	}()
	if cmd.Wait() != nil {
		return failed
	}
	return []byte{0, 0, 0, 0}
}
