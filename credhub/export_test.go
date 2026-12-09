package credhub

import (
	"time"

	"golang.org/x/crypto/ssh"
)

func NewSSHProxyDialerForTest(files []string, keepAlive time.Duration) ProxyDialer {
	return &sshProxyDialer{knownHostsFiles: files, keepAlive: keepAlive}
}

func SSHKeygenHintForTest(hostport string) string {
	return sshKeygenHint(hostport)
}

func HostKeyAlgorithmsForTest(knownTypes []string) []string {
	return orderHostKeyAlgorithms(knownTypes)
}

func PlainHostKeyAlgorithmsForTest() []string {
	return append([]string(nil), plainDefaults...)
}

func KeepAliveForTest(client *ssh.Client, interval time.Duration) {
	keepAlive(client, interval)
}
