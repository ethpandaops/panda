# Time-limited access

`panda access` asks for access you don't have, for a limited time. A person approves each request in a browser. It uses the same access list and sign-in as `panda kube setup` ([docs/kube.md](kube.md)).

```text
panda access request ACTION RESOURCE [--for DURATION] [--future-sessions] [--wait [--timeout DURATION]]
panda access list
panda access delete ID
panda access revoke PERSON [--reason TEXT] [--no-browser]
```

- `request` prints the approval link and the request's ID on stdout, one per line, and everything else on stderr. `--wait` exits 0 once it's approved, and 1 when it's deleted, expires or `--timeout` (15 minutes) passes. `--future-sessions` covers all your agent sessions, including ones that start later, and only a person can ask for it.
- `list` shows the requests and grants you may manage.
- `delete` withdraws a request or ends a grant.
- `revoke` opens the page that ends all of a person's access. Nothing happens until an admin confirms there.

`-o json` prints the service's answer instead. The service's policy decides which actions and resources exist, how long access lasts and who approves; `panda` prints its reasons when it refuses.

## The access entry's approvals block says where to go

```yaml
access:
  - issuer_url: https://id.example.com/o/people/
    client_id: people
    approvals:
      url: https://approvals.example.com
      audience: approvals                     # panda exchanges a token for this client
```

Both fields are required. `url` must be `https`, or `http` on a loopback address, with no user, query or fragment. With several services in the list, pick one with `--url`.

A proxy older than this setting refuses to start with it, so update the proxy before you add the block to its config.

## Where the token goes

panda sends the exchanged token only to `url`, and follows no redirects. A service in your own config needs no flag. A service from a served list needs `--accept-changes` the first time you use it, and again when the list changes its URL, audience, issuer or client. Until then panda makes no token and sends nothing: it prints the service and the command that accepts it, such as

```text
panda access list --accept-changes
```

Add `--url` when the list has several services. Check the URL and the audience before you run it, because panda will send that service tokens in your name. Accepting pins the service and forgets pinned services the list no longer has. `panda auth login` doesn't sign you in for an approvals service; its first use does.

`audience` must not be one that a cluster or an `ssh` block uses, in the list or among the destinations panda has pinned. panda refuses such a service even with `--accept-changes`, because its tokens would open that cluster. Nor may another approvals service, cluster or SSH CA at the same identity provider take over the audience of one that's pinned. If a service really moved to another entry, remove its old pin from `access_pins.json`, or put the new one in your own `access` section.

## What the service answers

| Request | Answer |
| --- | --- |
| `POST /requests` with `action`, `resource`, `expires_in` in seconds and `future_sessions` | `201` with the request |
| `GET /requests/ID` | The request, or `404` once it's deleted or over |
| `GET /grants` | `{"grants": [...]}` |
| `DELETE /grants/ID` | `204` |
| `/revoke/PERSON?reason=TEXT` | A page for a browser |

A request is `{"id", "status", "approve", "approver", "grant": {"subject", "requester", "owner", "action", "resource", "expires_at"}}`. `status` is `pending` or `approved`, and `approve` is a link under `url`. An error is `{"error", "problems": [...]}`.
