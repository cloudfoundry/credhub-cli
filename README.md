# <div align="center"><img src="https://raw.githubusercontent.com/cloudfoundry-incubator/credhub/master/docs/images/logo.png" alt="CredHub"></div>

[![slack.cloudfoundry.org](https://slack.cloudfoundry.org/badge.svg)](https://slack.cloudfoundry.org)
[![GoDoc](https://godoc.org/github.com/golang/gddo?status.svg)](http://godoc.org/code.cloudfoundry.org/credhub-cli/credhub)

CredHub manages credentials like passwords, certificates, certificate authorities, ssh keys, rsa keys and arbitrary values (strings and JSON blobs). CredHub provides a CLI and API to get, set, generate and securely store such credentials.

* [CredHub Tracker](https://www.pivotaltracker.com/n/projects/1977341)

See additional repos for more info:

* [credhub](https://code.cloudfoundry.org/credhub) :     CredHub server code
* [credhub-acceptance-tests](https://github.com/cloudfoundry-incubator/credhub-acceptance-tests) : Integration tests
* [credhub-release](https://github.com/pivotal-cf/credhub-release) : BOSH release of CredHub server

### Installing the CLI

#### Operating system compatibility

The `credhub` CLI is tested on Linux and Mac OS, and is supported on these systems.
It is not tested or supported on Windows, though it has been known to work at some point.

#### MacOS X with Homebrew
```bash
  brew install cloudfoundry/tap/credhub-cli
```

#### Linux and Windows
Download and install the desired release from the [release page](https://github.com/cloudfoundry-incubator/credhub-cli/releases).

### Building the CLI:

`make` (first time only to get dependencies, will also run specs)

`make build`

### Go Client

This repository contains a Go client library that can be used independently of the CredHub CLI.  Documentation for this library can be found [here](https://godoc.org/code.cloudfoundry.org/credhub-cli/credhub).


### Usage:

CredHub CLI can be used to manage credentials stored in a CredHub server. You must first target the CredHub server using the `api` command. Once targeted, you must login with either user or client credentials. Future commands will be sent to the targeted server. For additional information on how to perform CLI operations, you may review the examples shown [here][1] or review the help menus with the commands `credhub --help` and `credhub <command> --help`.

#### Debug Mode:

To see the API calls made by each CLI command, `export CREDHUB_DEBUG=true`.

#### Config Location:

By default, the CLI stores its configuration (`config.json`) in a `.credhub` directory inside the current user's home directory (`$HOME` on Linux/macOS, `%USERPROFILE%` on Windows). Set `CREDHUB_HOME` to override this and store the configuration under a different directory instead.

#### Proxy (CREDHUB_PROXY):

To reach CredHub through an SSH jumpbox, set `CREDHUB_PROXY` to `ssh+socks5://<user>@<jumpbox-host>:<port>?private-key=<path-to-private-key>`, the form `bbl print-env` emits.

The CLI verifies the jumpbox host key against `~/.ssh/known_hosts` and `/etc/ssh/ssh_known_hosts`, the same files OpenSSH uses. If the jumpbox has no entry, the CLI connects without verifying it; it never writes to known_hosts. If the recorded key does not match, which is common after bbl recreates the jumpbox, the connection fails. If you trust the new jumpbox, remove the old entry with `ssh-keygen -R <host>` and connect again.

[1]:https://docs.cloudfoundry.org/api/credhub/
