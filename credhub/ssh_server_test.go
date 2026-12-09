package credhub_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type testSSHServer struct {
	listener net.Listener
	config   *ssh.ServerConfig
	wg       sync.WaitGroup

	publicKeyCalls atomic.Int32
	keepAliveCount atomic.Int32

	mu       sync.Mutex
	lastUser string
	conns    []net.Conn
}

func (s *testSSHServer) Addr() string { return s.listener.Addr().String() }

func (s *testSSHServer) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *testSSHServer) PublicKeyCalls() int { return int(s.publicKeyCalls.Load()) }

func (s *testSSHServer) KeepAliveCount() int { return int(s.keepAliveCount.Load()) }

func (s *testSSHServer) CloseConns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		_ = c.Close()
	}
}

func (s *testSSHServer) LastUser() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastUser
}

func newHostSigner(kind string) ssh.Signer {
	var key interface{}
	var err error
	switch kind {
	case "ed25519":
		_, key, err = ed25519.GenerateKey(rand.Reader)
	case "ecdsa":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "rsa":
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	default:
		Fail("unknown key kind " + kind)
	}
	Expect(err).NotTo(HaveOccurred())
	signer, err := ssh.NewSignerFromKey(key)
	Expect(err).NotTo(HaveOccurred())
	return signer
}

func startSSHServer(hostKeys ...ssh.Signer) *testSSHServer {
	s := &testSSHServer{}
	s.config = &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.publicKeyCalls.Add(1)
			s.mu.Lock()
			s.lastUser = conn.User()
			s.mu.Unlock()
			return &ssh.Permissions{}, nil
		},
	}
	for _, k := range hostKeys {
		s.config.AddHostKey(k)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	s.listener = l

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, c)
			s.mu.Unlock()
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.serve(c)
			}()
		}
	}()

	DeferCleanup(func() {
		_ = l.Close()
		s.mu.Lock()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
	})
	return s
}

func (s *testSSHServer) serve(c net.Conn) {
	defer c.Close() //nolint:errcheck
	conn, chans, reqs, err := ssh.NewServerConn(c, s.config)
	if err != nil {
		return
	}

	go func() {
		for r := range reqs {
			if r.Type == "bosh-cli-keep-alive@bosh.io" {
				s.keepAliveCount.Add(1)
			}
			if r.WantReply {
				_ = r.Reply(r.Type == "bosh-cli-keep-alive@bosh.io", nil)
			}
		}
	}()

	for newCh := range chans {
		if newCh.ChannelType() != "direct-tcpip" {
			_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		var payload struct {
			Host     string
			Port     uint32
			OrigHost string
			OrigPort uint32
		}
		if err := ssh.Unmarshal(newCh.ExtraData(), &payload); err != nil {
			_ = newCh.Reject(ssh.ConnectionFailed, "bad payload")
			continue
		}
		target, err := net.Dial("tcp", net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port))))
		if err != nil {
			_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			_ = target.Close()
			continue
		}
		go ssh.DiscardRequests(chReqs)
		go func() {
			defer ch.Close()     //nolint:errcheck
			defer target.Close() //nolint:errcheck
			_, _ = io.Copy(target, ch)
		}()
		go func() {
			defer ch.Close()     //nolint:errcheck
			defer target.Close() //nolint:errcheck
			_, _ = io.Copy(ch, target)
		}()
	}
	_ = conn.Close()
}

func startEchoServer() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close() //nolint:errcheck
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	DeferCleanup(func() { _ = l.Close() })
	return l.Addr().String()
}

func writeKnownHosts(lines ...string) string {
	path := filepath.Join(GinkgoT().TempDir(), "known_hosts")
	content := ""
	for _, l := range lines {
		content += l + "\n"
	}
	Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
	return path
}

func knownHostsLine(hostport string, key ssh.PublicKey) string {
	return knownhosts.Line([]string{hostport}, key)
}

func newClientPrivateKeyPEM() string {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	block, err := ssh.MarshalPrivateKey(priv, "")
	Expect(err).NotTo(HaveOccurred())
	return string(pem.EncodeToMemory(block))
}
