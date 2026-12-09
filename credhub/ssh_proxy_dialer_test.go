package credhub_test

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"code.cloudfoundry.org/credhub-cli/credhub"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

var _ = Describe("sshProxyDialer", func() {
	var clientKey string

	BeforeEach(func() {
		clientKey = newClientPrivateKeyPEM()
	})

	dialer := func(files ...string) credhub.ProxyDialer {
		return credhub.NewSSHProxyDialerForTest(files, 30*time.Second)
	}

	Describe("known host", func() {
		It("connects when the recorded key matches", func() {
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			kh := writeKnownHosts(knownHostsLine(server.Addr(), hostKey.PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())
			Expect(dial).NotTo(BeNil())
		})

		It("returns a DialFunc that tunnels", func() {
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			echo := startEchoServer()
			kh := writeKnownHosts(knownHostsLine(server.Addr(), hostKey.PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())

			conn, err := dial("tcp", echo)
			Expect(err).NotTo(HaveOccurred())
			defer conn.Close() //nolint:errcheck

			_, err = conn.Write([]byte("hello"))
			Expect(err).NotTo(HaveOccurred())
			buf := make([]byte, 5)
			_, err = io.ReadFull(conn, buf)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(buf)).To(Equal("hello"))
		})
	})

	Describe("unknown host", func() {
		It("connects silently when the host is unknown", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			other := newHostSigner("ed25519")
			kh := writeKnownHosts(knownHostsLine("10.9.9.9:22", other.PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())
			Expect(dial).NotTo(BeNil())
		})
	})

	Describe("mismatching key", func() {
		It("fails with an ssh-keygen -R hint when a same-type key mismatches", func() {
			presented := newHostSigner("ed25519")
			recorded := newHostSigner("ed25519")
			server := startSSHServer(presented)
			kh := writeKnownHosts(
				"# a comment",
				knownHostsLine(server.Addr(), recorded.PublicKey()),
			)

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring(ssh.FingerprintSHA256(presented.PublicKey())))
			Expect(err.Error()).To(ContainSubstring(kh + ":2"))
			Expect(err.Error()).To(ContainSubstring(fmt.Sprintf(`ssh-keygen -R "[127.0.0.1]:%d"`, server.Port())))
			Expect(server.PublicKeyCalls()).To(Equal(0))
		})
	})

	Describe("host key algorithm negotiation", func() {
		It("connects when known ed25519 and the server also offers ecdsa", func() {
			ed := newHostSigner("ed25519")
			server := startSSHServer(newHostSigner("ecdsa"), ed)
			kh := writeKnownHosts(knownHostsLine(server.Addr(), ed.PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())
			Expect(dial).NotTo(BeNil())
		})

		It("fails with the mismatch message when the server no longer offers the recorded key type", func() {
			recorded := newHostSigner("ed25519")
			server := startSSHServer(newHostSigner("ecdsa"))
			kh := writeKnownHosts(knownHostsLine(server.Addr(), recorded.PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring("does not match the one recorded in known_hosts"))
			Expect(err.Error()).NotTo(ContainSubstring("no common algorithm"))
			Expect(server.PublicKeyCalls()).To(Equal(0))
		})

		It("treats a host covered only by a @cert-authority line as unknown", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			ca := newHostSigner("ed25519").PublicKey()
			kh := writeKnownHosts(fmt.Sprintf("@cert-authority [*]:%d ", server.Port()) + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(ca))))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())
			Expect(dial).NotTo(BeNil())
		})

		DescribeTable("orders host key algorithms without restricting them",
			func(known []string, prefix []string) {
				got := credhub.HostKeyAlgorithmsForTest(known)
				Expect(got[:len(prefix)]).To(Equal(prefix))
				Expect(got).To(ConsistOf(credhub.PlainHostKeyAlgorithmsForTest()))
			},
			Entry("unknown host", nil, credhub.PlainHostKeyAlgorithmsForTest()),
			Entry("ed25519 known", []string{"ssh-ed25519"}, []string{"ssh-ed25519"}),
			Entry("rsa known", []string{"ssh-rsa"}, []string{"rsa-sha2-512", "rsa-sha2-256", "ssh-rsa"}),
			Entry("duplicate types", []string{"ssh-ed25519", "ssh-ed25519"}, []string{"ssh-ed25519"}),
			Entry("unrecognised type ignored", []string{"sk-foo@example.com", "ssh-ed25519"}, []string{"ssh-ed25519"}),
			Entry("want order preserved", []string{"ssh-ed25519", "ssh-rsa"},
				[]string{"ssh-ed25519", "rsa-sha2-512", "rsa-sha2-256", "ssh-rsa"}),
			Entry("ml-dsa known is ordered first", []string{"ssh-mldsa-65"}, []string{"ssh-mldsa-65"}),
			Entry("ssh-dss known is ignored", []string{"ssh-dss"}, credhub.PlainHostKeyAlgorithmsForTest()),
		)

		It("pins plainDefaults to the vendored x/crypto defaults without certificate algorithms", func() {
			Expect(credhub.PlainHostKeyAlgorithmsForTest()).To(Equal([]string{
				ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
				ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSA,
				ssh.KeyAlgoED25519,
				ssh.KeyAlgoMLDSA44, ssh.KeyAlgoMLDSA65, ssh.KeyAlgoMLDSA87, ssh.KeyAlgoMLDSA44Ed25519,
			}))
		})
	})

	Describe("known_hosts file handling", func() {
		writeFileAt := func(path string, lines ...string) string {
			Expect(os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)).To(Succeed())
			return path
		}

		It("fails on a @revoked entry", func() {
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			host := knownhosts.Normalize(server.Addr())
			kh := writeKnownHosts("@revoked " + knownHostsLine(host, hostKey.PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring("marked @revoked in " + kh + ":1"))
			Expect(err.Error()).To(ContainSubstring(ssh.FingerprintSHA256(hostKey.PublicKey())))
			Expect(err.Error()).NotTo(ContainSubstring("ssh-keygen -R"))
			Expect(server.PublicKeyCalls()).To(Equal(0))
		})

		It("matches a hashed entry", func() {
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			hashed := knownhosts.HashHostname(knownhosts.Normalize(server.Addr()))
			kh := writeKnownHosts(knownHostsLine(hashed, hostKey.PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())
			Expect(dial).NotTo(BeNil())
		})

		It("fails on a hashed entry with a mismatched key", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			hashed := knownhosts.HashHostname(knownhosts.Normalize(server.Addr()))
			kh := writeKnownHosts(knownHostsLine(hashed, newHostSigner("ed25519").PublicKey()))

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring(kh + ":1"))
			Expect(server.PublicKeyCalls()).To(Equal(0))
		})

		It("skips missing known_hosts files", func() {
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			missing := filepath.Join(GinkgoT().TempDir(), "does-not-exist")
			kh := writeKnownHosts(knownHostsLine(server.Addr(), hostKey.PublicKey()))

			dial, err := dialer(missing, kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())
			Expect(dial).NotTo(BeNil())
		})

		It("keeps loading files after a missing one", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			missing := filepath.Join(GinkgoT().TempDir(), "does-not-exist")
			kh := writeKnownHosts(knownHostsLine(server.Addr(), newHostSigner("ed25519").PublicKey()))

			dial, err := dialer(missing, kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring(kh + ":1"))
			Expect(server.PublicKeyCalls()).To(Equal(0))
		})

		It("fails closed on an unreadable known_hosts file", func() {
			if os.Geteuid() == 0 || runtime.GOOS == "windows" {
				Skip("file permissions are not enforced for this user/platform")
			}
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			kh := writeKnownHosts(knownHostsLine(server.Addr(), hostKey.PublicKey()))
			Expect(os.Chmod(kh, 0o000)).To(Succeed())
			DeferCleanup(func() { _ = os.Chmod(kh, 0o600) })

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring("read known_hosts file " + kh))
		})

		It("fails closed on an unparseable known_hosts file", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			kh := writeKnownHosts("garbage-line-without-key")

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(HavePrefix("parse known_hosts file:"))
		})

		It("merges entries across multiple files", func() {
			presented := newHostSigner("ed25519")
			server := startSSHServer(presented)
			dir := GinkgoT().TempDir()
			file1 := writeFileAt(filepath.Join(dir, "kh1"), knownHostsLine("10.9.9.9:22", newHostSigner("ed25519").PublicKey()))
			file2 := writeFileAt(filepath.Join(dir, "kh2"), knownHostsLine(server.Addr(), newHostSigner("ed25519").PublicKey()))

			dial, err := dialer(file1, file2).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring(file2 + ":1"))
			Expect(server.PublicKeyCalls()).To(Equal(0))
		})

		It("fails on a mismatch in the first of several files", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			dir := GinkgoT().TempDir()
			file1 := writeFileAt(filepath.Join(dir, "kh1"), knownHostsLine(server.Addr(), newHostSigner("ed25519").PublicKey()))
			file2 := writeFileAt(filepath.Join(dir, "kh2"), knownHostsLine("10.9.9.9:22", newHostSigner("ed25519").PublicKey()))

			dial, err := dialer(file1, file2).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring(file1 + ":1"))
			Expect(server.PublicKeyCalls()).To(Equal(0))
		})

		It("does not let a @cert-authority line hide a plain-key mismatch", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			ca := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(newHostSigner("ed25519").PublicKey())))
			kh := writeKnownHosts(
				fmt.Sprintf("@cert-authority [*]:%d %s", server.Port(), ca),
				knownHostsLine(server.Addr(), newHostSigner("ed25519").PublicKey()),
			)

			dial, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(ContainSubstring(kh + ":2"))
		})
	})

	Describe("keep-alive", func() {
		It("sends bosh-cli-keep-alive@bosh.io at the interval", func() {
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			kh := writeKnownHosts(knownHostsLine(server.Addr(), hostKey.PublicKey()))

			_, err := credhub.NewSSHProxyDialerForTest([]string{kh}, 50*time.Millisecond).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())

			Eventually(server.KeepAliveCount, time.Second).Should(BeNumerically(">=", 2))
		})

		It("stops sending keep-alives after the connection closes", func() {
			server := startSSHServer(newHostSigner("ed25519"))
			clientSigner, err := ssh.ParsePrivateKey([]byte(clientKey))
			Expect(err).NotTo(HaveOccurred())
			client, err := ssh.Dial("tcp", server.Addr(), &ssh.ClientConfig{
				User:            "jumpbox",
				Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientSigner)},
				HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { _ = client.Close() })

			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				credhub.KeepAliveForTest(client, 50*time.Millisecond)
				close(done)
			}()

			Eventually(server.KeepAliveCount, time.Second).Should(BeNumerically(">=", 1))
			server.CloseConns()
			Eventually(done, time.Second).Should(BeClosed())

			n := server.KeepAliveCount()
			Consistently(server.KeepAliveCount, 300*time.Millisecond).Should(Equal(n))
		})
	})

	Describe("dialer inputs and errors", func() {
		It("defaults an empty user to jumpbox", func() {
			hostKey := newHostSigner("ed25519")
			server := startSSHServer(hostKey)
			kh := writeKnownHosts(knownHostsLine(server.Addr(), hostKey.PublicKey()))

			_, err := dialer(kh).Dialer("", clientKey, server.Addr())
			Expect(err).NotTo(HaveOccurred())
			Expect(server.LastUser()).To(Equal("jumpbox"))
		})

		It("returns 'parse private key' for a bad key", func() {
			dial, err := dialer().Dialer("u", "not a key", "127.0.0.1:22")
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(HavePrefix("parse private key: "))
		})

		It("wraps connection errors as 'ssh dial'", func() {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			Expect(err).NotTo(HaveOccurred())
			addr := l.Addr().String()
			Expect(l.Close()).To(Succeed())

			dial, err := dialer(writeKnownHosts()).Dialer("u", clientKey, addr)
			Expect(err).To(HaveOccurred())
			Expect(dial).To(BeNil())
			Expect(err.Error()).To(HavePrefix("ssh dial: "))
		})
	})

	Describe("ssh-keygen hint", func() {
		DescribeTable("formats the -R argument",
			func(hostport, expected string) {
				Expect(credhub.SSHKeygenHintForTest(hostport)).To(Equal(expected))
			},
			Entry("port 22 is bare", "10.0.0.6:22", "10.0.0.6"),
			Entry("other ports are bracketed and quoted", "127.0.0.1:2222", `"[127.0.0.1]:2222"`),
		)
	})
})
