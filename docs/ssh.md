# SSH access

`panda ssh` logs in to a host with a short-lived SSH certificate for that one host, signed by a [step-ca](https://smallstep.com/docs/step-ca/) SSH CA, through a jump host, with its own SSH client, so it needs no OpenSSH and works with any ssh you have or none. It uses the same access list and the same sign-in as `panda kube setup` ([docs/kube.md](kube.md)), which `panda auth login` makes, so with a panda server that serves the list, it needs no configuration.

```text
panda ssh [-l USER] [--lifetime DURATION] [-t] [USER@]HOST.DOMAIN [COMMAND...]
panda ssh cert [-l USER] [--lifetime DURATION] [USER@]HOST.DOMAIN
panda ssh setup [--ssh-config PATH] [--accept-changes]
```

`panda ssh` stops reading flags at the destination, so `panda ssh web-1.prod-eu ls -la` runs `ls -la` on the host. Without a command it opens a shell in a remote terminal of your terminal's size and type and follows resizes; `-t` asks for a terminal with a command too. Use `panda ssh setup` and plain `ssh` for scp, rsync and port forwards.

## The access entry's ssh block says where to go

```yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people
    ssh:
      ca_url: https://ca.example.com          # step-ca, reached over HTTPS verified by the system roots
      audience: ssh-ca                        # the CA's OIDC provisioner client
      jump: jump@ssh.example.com:2222
      jump_host_key: ssh-ed25519 AAAA...      # the jump host's key, which ssh requires
      domains: [prod-eu]                      # panda ssh handles HOST.prod-eu
      user: root                              # default account; -l or USER@ overrides it
      lifetime: 1h                            # people's certificates; default 1h
```

| Field | Meaning |
| --- | --- |
| `ca_url`, `audience` | Required. panda exchanges a token for `audience` and sends it to `POST {ca_url}/1.0/ssh/sign`. |
| `jump`, `jump_host_key` | `[USER@]HOST[:PORT]` of the jump host, with a numeric port, and its public key, in `authorized_keys` form. panda refuses to use a jump host without a key. Leave both out to connect directly. |
| `domains` | DNS names, such as `prod-eu` or `hosts.example.com`. The entry with a domain that the destination ends in handles it. No domain in a list may equal another or be under another, so one entry handles each host. A domain in your own config wins over a served one that is the same, under it or above it. |
| `user` | The account when neither `-l` nor `USER@` names one. Defaults to your local user name. |
| `lifetime` | A Go duration, sent as the certificate's `validBefore`. Default `1h`. With a subject token command, certificates last at most `5m`. `--lifetime` overrides both. |

panda writes these values into an ssh config and an ssh command line, so it checks them first, in your config and in the list the server serves alike. Account names, in `user`, in `jump` and on the command line, use only letters, digits, `.`, `_` and `-`, and don't start with `-` or `.`. Domains, jump hosts and the host you type are DNS names, or an IP address for the jump host. `ca_url` must be `https`, or `http` on a loopback address, and no field may hold a control character. panda refuses an access list that breaks these rules, and a destination or `-l` that does.

## Each certificate is for one host

panda asks for a user certificate whose single principal is `USER@HOST.DOMAIN`, with the host name lowercased, and checks that the CA signed exactly that, for its key. The CA, and the jump host that forwards only to the certificate's host, decide what that principal may do.

1. panda gets a token for `ssh.audience` the way `kube setup` gets one for a cluster: the output of `$PANDA_SUBJECT_TOKEN_COMMAND` or the entry's `subject_token_command`, exchanged at the subject token client, or a person's device login at `client_id`. A subject token command runs only for an entry your own config names. step-ca accepts each token once, so panda never caches it.
2. panda generates an ed25519 key in memory and sends `{"publicKey", "ott", "certType": "user", "principals", "validBefore"}` to the CA.
3. It writes the key with mode 0600, and the certificate next to it, to `<user cache>/panda/ssh/<hash of ca_url>/USER@HOST.DOMAIN` and `…-cert.pub`. It holds a lock per principal, so parallel runs sign once, and deletes expired neighbours.
4. It reuses the key and certificate while the certificate is valid, until 30 seconds before it expires, since a certificate only has to be valid when ssh connects. It reuses them only for the issuer, client and token source they were signed for, so an agent's command and a person's device login never share a certificate.

Tokens never appear on a command line: panda sends them over HTTPS, follows no redirects from the CA, and the ssh that `panda ssh setup` configures gets only file paths.

`panda ssh` exits with the remote command's status. Before ssh runs, it exits 1 with a reason when no entry handles the domain, the sign-in fails, or the CA refuses: 401 means it rejected the token, 403 that its policy refused the principal or lifetime. `panda ssh cert` prints the key's path once a valid certificate is in place.

## The CA and jump host are pinned on first use

panda pins each SSH domain's issuer and client, CA URL, audience, jump host and jump host key the first time it uses the access list, as it does for clusters ([docs/kube.md](kube.md#panda-pins-the-destinations-of-the-first-list-it-sees)). `panda ssh setup` prints them. `panda ssh`, `panda ssh cert` and `panda ssh setup` refuse a served list that changes any of them or adds a domain, before asking for a token, and `panda ssh setup --accept-changes` accepts the change and rewrites the ssh config to match. A served domain is checked against every pinned domain that it equals, is under or is above, so a list that names `example.com` where `hosts.example.com` is pinned, or the other way round, is a change too; accepting it replaces those pins. An ssh block in your own config is pinned as it is, without the flag.

## Host keys: the jump host is pinned, hosts behind it are trusted on first use

`panda ssh` connects with `golang.org/x/crypto/ssh`. It logs in to the jump host as its user with the host's certificate, forwards to `HOST.DOMAIN:22` through it, and logs in there with the same certificate. The ssh config that `panda ssh setup` writes does the same with OpenSSH:

```text
ssh -i KEY -o CertificateFile=KEY-cert.pub -o IdentitiesOnly=yes \
    -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=<config dir>/panda/ssh_known_hosts \
    -o ProxyCommand='ssh -W %h:%p -p PORT -i KEY -o CertificateFile=KEY-cert.pub -o IdentitiesOnly=yes
                     -o StrictHostKeyChecking=yes -o UserKnownHostsFile=<cache>/jump_known_hosts
                     -o GlobalKnownHostsFile=/dev/null JUMPUSER@JUMPHOST' \
    -- USER@HOST.DOMAIN [COMMAND...]
```

- **The jump host** must present `jump_host_key`. `panda ssh` compares the key it presents with that one. For plain ssh, panda writes that key alone into its own known_hosts file before every connection, and the inner ssh checks strictly against it. Either way a different key stops the connection.
- **Hosts behind it** are recorded the first time you connect, in `ssh_known_hosts` in panda's config directory (`~/.config/panda/` by default), and must present the same key after that. `panda ssh` and plain ssh share the file, and panda never writes `~/.ssh/known_hosts`. A changed key stops `panda ssh` with the `ssh-keygen -R` command that forgets the old one.
- **The machine's own known hosts** count too, as they do for OpenSSH: `panda ssh` also reads `/etc/ssh/ssh_known_hosts` and `/etc/ssh/ssh_known_hosts2`, and never writes them. A host listed there must present the key listed there, and is not trusted on first use. A host that an `@cert-authority` line covers must present a host certificate from that CA for its name, so a certificate from another CA stops the connection; a host that presents only a plain key is trusted on first use as before.
- Plain ssh's jump hop uses ProxyCommand rather than `-J`, because the ssh that ProxyJump starts gets neither `-i` nor `-o`, and the jump host needs the same certificate.

## ssh setup lets plain ssh, scp and rsync in

`panda ssh setup` writes `ssh_config` in panda's config directory and makes `Include` of it the first line of `~/.ssh/config` (or `--ssh-config`). ssh keeps the first value it reads for each option, and an Include after a `Host` line would only apply inside that block. Nothing else in your ssh config changes, and running setup again rewrites panda's file.

```text
Host *.prod-eu
  User root
Match host "*.prod-eu" exec "panda ssh cert -- '%r@%h'"
  IdentityFile <cache>/panda/ssh/<ca>/%r@%h
  CertificateFile <cache>/panda/ssh/<ca>/%r@%h-cert.pub
  IdentitiesOnly yes
  StrictHostKeyChecking accept-new
  UserKnownHostsFile <config dir>/panda/ssh_known_hosts
  ProxyCommand ssh -W %h:%p -p 2222 -i <cache>/panda/ssh/<ca>/%r@%h ... jump@ssh.example.com
```

ssh loads its certificate files before it connects, so the certificate comes from the `exec` hook, which runs `panda ssh cert` for every connection to a matching host and no other. `%r` is the `User` above unless the command line names one. Run setup again when the list's SSH domains change, and with `--accept-changes` when its jump hosts or CAs change: until then, `panda ssh cert` refuses and the hook doesn't match.
