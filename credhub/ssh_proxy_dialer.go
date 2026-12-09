package credhub

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	proxy "github.com/cloudfoundry/socks5-proxy"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type sshProxyDialer struct {
	knownHostsFiles []string
	keepAlive       time.Duration
}

func newSSHProxyDialer(knownHostsFiles []string) *sshProxyDialer {
	return &sshProxyDialer{knownHostsFiles: knownHostsFiles, keepAlive: 30 * time.Second}
}

func defaultKnownHostsFiles() []string {
	var files []string
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".ssh", "known_hosts"))
	}
	return append(files, "/etc/ssh/ssh_known_hosts")
}

func (d *sshProxyDialer) Dialer(username, privateKey, hostport string) (proxy.DialFunc, error) {
	if username == "" {
		username = "jumpbox"
	}

	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	if err != nil {
		return nil, fmt.Errorf("parse private key: %s", err)
	}

	raw, ca, err := d.loadKnownHosts()
	if err != nil {
		return nil, err
	}

	knownTypes, err := probeKnownKeyTypes(raw, ca, hostport)
	if err != nil {
		return nil, err
	}

	verify := func(host string, remote net.Addr, key ssh.PublicKey) error {
		return classify(hostport, key, raw(host, remote, key), ca)
	}

	cfg := proxy.NewSSHClientConfig(username, verify, ssh.PublicKeys(signer))
	cfg.HostKeyAlgorithms = orderHostKeyAlgorithms(knownTypes)
	client, err := ssh.Dial("tcp", hostport, cfg)
	if err != nil {
		return nil, fmt.Errorf("ssh dial: %s", err)
	}

	go keepAlive(client, d.keepAlive)

	return client.Dial, nil
}

func keepAlive(client *ssh.Client, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		if _, _, err := client.SendRequest("bosh-cli-keep-alive@bosh.io", true, nil); err != nil {
			return
		}
	}
}

type knownHostsLine struct {
	filename string
	line     int
}

// certAuthorityLines records the known_hosts lines marked @cert-authority.
// KeyError.Want includes them, but they are CA entries, not host keys.
type certAuthorityLines map[knownHostsLine]struct{}

func (c certAuthorityLines) filter(keys []knownhosts.KnownKey) []knownhosts.KnownKey {
	var kept []knownhosts.KnownKey
	for _, k := range keys {
		if _, isCA := c[knownHostsLine{k.Filename, k.Line}]; !isCA {
			kept = append(kept, k)
		}
	}
	return kept
}

func (d *sshProxyDialer) loadKnownHosts() (ssh.HostKeyCallback, certAuthorityLines, error) {
	var existing []string
	ca := certAuthorityLines{}
	for _, path := range d.knownHostsFiles {
		content, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read known_hosts file %s: %w", path, err)
		}
		existing = append(existing, path)
		for i, l := range strings.Split(string(content), "\n") {
			if fields := strings.Fields(l); len(fields) > 0 && fields[0] == "@cert-authority" {
				ca[knownHostsLine{path, i + 1}] = struct{}{}
			}
		}
	}

	if len(existing) == 0 {
		return func(string, net.Addr, ssh.PublicKey) error { return &knownhosts.KeyError{} }, ca, nil
	}

	cb, err := knownhosts.New(existing...)
	if err != nil {
		return nil, nil, fmt.Errorf("parse known_hosts file: %w", err)
	}
	return cb, ca, nil
}

// plainDefaults is x/crypto's default host key algorithm list without the
// certificate algorithms.
var plainDefaults = []string{
	ssh.KeyAlgoECDSA256,
	ssh.KeyAlgoECDSA384,
	ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA256,
	ssh.KeyAlgoRSASHA512,
	ssh.KeyAlgoRSA,
	ssh.KeyAlgoED25519,
	ssh.KeyAlgoMLDSA44,
	ssh.KeyAlgoMLDSA65,
	ssh.KeyAlgoMLDSA87,
	ssh.KeyAlgoMLDSA44Ed25519,
}

// orderHostKeyAlgorithms puts the algorithms for the already-known key types
// first and keeps every other default after them; it never restricts the list.
func orderHostKeyAlgorithms(knownTypes []string) []string {
	ordered := make([]string, 0, len(plainDefaults)+2)
	seen := map[string]bool{}
	add := func(algos ...string) {
		for _, a := range algos {
			if !seen[a] {
				seen[a] = true
				ordered = append(ordered, a)
			}
		}
	}
	for _, t := range knownTypes {
		switch t {
		case ssh.KeyAlgoRSA:
			add(ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA)
		case ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoED25519,
			ssh.KeyAlgoMLDSA44, ssh.KeyAlgoMLDSA65, ssh.KeyAlgoMLDSA87, ssh.KeyAlgoMLDSA44Ed25519:
			add(t)
		}
	}
	add(plainDefaults...)
	return ordered
}

// probeKnownKeyTypes asks the known_hosts callback which key entries exist for
// hostport, using a throwaway key that can never match or be revoked.
func probeKnownKeyTypes(raw ssh.HostKeyCallback, ca certAuthorityLines, hostport string) ([]string, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("ssh dial: %s", err)
	}
	throwaway, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		return nil, fmt.Errorf("ssh dial: %s", err)
	}

	err = raw(hostport, &net.TCPAddr{}, throwaway)
	var keyErr *knownhosts.KeyError
	if errors.As(err, &keyErr) {
		want := ca.filter(keyErr.Want)
		types := make([]string, 0, len(want))
		for _, k := range want {
			types = append(types, k.Key.Type())
		}
		return types, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ssh dial: %s", err)
	}
	return nil, nil
}

func classify(hostport string, key ssh.PublicKey, err error, ca certAuthorityLines) error {
	if err == nil {
		return nil
	}

	var revoked *knownhosts.RevokedError
	if errors.As(err, &revoked) {
		return fmt.Errorf("SSH jumpbox host key verification failed for %s.\n"+
			"The host key presented by the jumpbox is marked @revoked in %s:%d.\n"+
			"  Presented key:     %s (%s)",
			hostport, revoked.Revoked.Filename, revoked.Revoked.Line,
			ssh.FingerprintSHA256(key), key.Type())
	}

	var keyErr *knownhosts.KeyError
	if errors.As(err, &keyErr) {
		want := ca.filter(keyErr.Want)
		if len(want) == 0 {
			return nil
		}
		return fmt.Errorf("SSH jumpbox host key verification failed for %s.\n"+
			"The host key presented by the jumpbox does not match the one recorded in known_hosts.\n"+
			"  Presented key:     %s (%s)\n"+
			"  Conflicting entry: %s:%d\n"+
			"This can happen if the jumpbox was recreated (for example by bbl) and an old entry remains from a previous `bbl ssh --jumpbox`.\n"+
			"If you trust the new jumpbox, remove the old entry:\n"+
			"  ssh-keygen -R %s",
			hostport, ssh.FingerprintSHA256(key), key.Type(),
			want[0].Filename, want[0].Line, sshKeygenHint(hostport))
	}

	return err
}

func sshKeygenHint(hostport string) string {
	n := knownhosts.Normalize(hostport)
	if strings.HasPrefix(n, "[") {
		return `"` + n + `"`
	}
	return n
}
