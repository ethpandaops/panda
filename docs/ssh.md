# SSH access

`panda ssh HOST.DOMAIN` opens a shell or runs a command on a host behind an SSH jump host, and `panda ssh setup` lets plain `ssh`, `scp` and `rsync` reach the same hosts. Both use short-lived SSH certificates from a [step-ca](https://smallstep.com/docs/step-ca/) SSH CA, which panda gets with the same sign-in as `panda kube token`.

```text
panda ssh [-l USER] [-t] [USER@]HOST.DOMAIN [COMMAND...]
panda login [--no-browser]
panda ssh setup [--no-browser]
panda ssh cert [USER@]HOST.DOMAIN
```

## The access list names the CA, the jump host and the domains

An access entry's `ssh` block, next to its `kubernetes` clusters, says how to reach its hosts. The [access list](kube.md#the-access-list-says-which-clusters-there-are) is served by the proxy and merged with your `access` config the same way.

```yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people
    subject_token_issuer_url: https://id.example.com/o/agents/
    subject_token_client_id: agents
    ssh:
      ca_url: https://ca.example.com        # step-ca, reached with the system's root certificates
      audience: ssh-ca                      # the CA provisioner's client ID
      jump: jump@ssh.example.com:2222       # [user@]host[:port]; leave out to connect directly
      jump_host_key: ssh-ed25519 AAAA...    # pins the jump host's key
      domains: [prod-eu, prod-us]           # hosts are HOST.prod-eu and HOST.prod-us
      user: root                            # default login user
      lifetime: 1h                          # people's certificates; default 1h
```

| Field | Meaning |
| --- | --- |
| `ca_url`, `audience` | Required. panda exchanges a token for `audience` and sends it to `ca_url`'s `POST /1.0/ssh/sign` as the one-time token. |
| `domains` | Required. A host `HOST.DOMAIN` belongs to the entry with that domain; the longest matching domain wins. Each domain appears in one entry only. |
| `jump`, `jump_host_key` | The jump host, and the key it must present. Without `jump_host_key`, panda trusts the jump host's key the first time, as it does for hosts. |
| `user` | The user to log in as when the command names none. Default: your local user name. |
| `lifetime` | How long people's certificates last. Default `1h`. With a subject token command, certificates last at most five minutes. |

## Every host gets its own certificate

panda asks the CA for a user certificate with one principal, `USER@HOST.DOMAIN`, for a key it keeps in `panda/ssh/<hash of ca_url>/` in your cache directory. The request carries a fresh token exchanged for `audience`, because the CA accepts each token once. Certificates are stored next to the key as `USER@HOST.DOMAIN-cert.pub` and reused while they are valid for at least another minute.

People exchange the login `panda login` stored, and sign in with the device flow when there is none. Agents set `$PANDA_SUBJECT_TOKEN_COMMAND`, or the entry's `subject_token_command` in local config, and panda exchanges that command's token at the subject token client, as for Kubernetes:

```bash
export PANDA_SUBJECT_TOKEN_COMMAND='workload-id --audience "$PANDA_SUBJECT_AUDIENCE"'
```

Both hops present the certificate: the jump host signs in the jump user with it and forwards only to the host it names, and the host signs in the user it names.

## panda ssh connects without OpenSSH

`panda ssh` is an SSH client built into panda, so it works where `ssh` is missing or too old. It connects to the jump host, checks its key against `jump_host_key`, forwards to `HOST.DOMAIN:22`, and checks the host's key against `ssh_known_hosts` in panda's config directory, adding it the first time like `StrictHostKeyChecking accept-new`.

- Without a command, and with a terminal on stdin, it opens a shell in a remote terminal of the same size and type, and follows resizes. `-t` asks for a terminal with a command too.
- With a command, it runs it and exits with its exit status.
- `-l USER` or `USER@` picks the user; otherwise the entry's `user`, then your local user name.

ssh runs panda for every connection, so `panda ssh` and the commands below read the access list the last `panda login`, `panda kube setup` or `panda ssh setup` saved in `infrastructure.json` in panda's config directory, with your `access` config applied. They ask no server.

## panda ssh setup configures plain ssh

`panda login` runs this after signing in, and `panda ssh setup` runs it alone. It writes `ssh_config` in panda's config directory (`~/.config/panda/ssh_config`) and adds one line to the top of `~/.ssh/config`:

```text
Include ~/.config/panda/ssh_config
```

It changes nothing else in `~/.ssh/config`, writes through a symlink to its target, and adds nothing when an `Include` of panda's file is already there. When that `Include` sits inside a `Host` or `Match` block, panda warns that ssh reads it only for those hosts. panda's file is panda's own and is replaced on every run:

```text
Host *.prod-eu *.prod-us
  User root
  IdentityFile ~/.cache/panda/ssh/1a2b3c4d5e6f7a8b/id_ed25519
  CertificateFile ~/.cache/panda/ssh/1a2b3c4d5e6f7a8b/%r@%h-cert.pub
  IdentitiesOnly yes
  UserKnownHostsFile ~/.config/panda/ssh_known_hosts
  StrictHostKeyChecking accept-new
  ProxyCommand panda ssh proxy %r@%h %p

Match host *.prod-eu,*.prod-us exec "panda ssh cert %r@%h"
```

- `Match exec` runs `panda ssh cert` before ssh loads its keys, so the host's certificate is fresh. ssh then offers only that key and certificate.
- `ProxyCommand` reaches the host through `panda ssh proxy`, which presents the same certificate to the jump host. `ProxyJump` can't, because ssh signs in to the jump host with the jump host's own settings.
- `panda ssh` and ssh share the known hosts file, so a host accepted by one is known to the other.
- The `Include` comes first because ssh keeps the first value it reads for each setting.

Setup also signs you in unless panda holds a login or a subject token command is set, so ssh never waits on a browser. It writes nothing when the access list has no SSH domains, and running it again with the same list changes nothing.
