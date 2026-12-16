# web

Frontend for hosted panda: sign-in, agent consent, device approval, connection management and admin usage. Vite, React, TypeScript, Tailwind CSS v4, shadcn/ui, TanStack Router and Query.

The Go server embeds `dist/` (see `embed.go`) and serves `index.html` for the SPA routes.

## Develop

```bash
pnpm install
pnpm dev:mock   # mocked API (MSW), no backend needed
pnpm dev        # proxies /api, /auth, /mcp and /.well-known to PANDA_BACKEND (default http://localhost:2480)
```

Mock scenarios are selected with a query parameter and persist for the browser tab:

| Parameter         | Scenario                                        |
| ----------------- | ----------------------------------------------- |
| `?mock=default`   | Signed in as an admin with three connections    |
| `?mock=empty`     | Signed in with no connections                   |
| `?mock=signedout` | Session returns 401                             |
| `?mock=error`     | Session works, every other API call returns 500 |
| `?mock=user`      | Signed in as a non-admin                        |

Mock consent requests: `/consent/req_claude` (verified) and `/consent/req_unverified`. Mock device code: `WDJB-MJHT`.

## Build and check

```bash
pnpm build      # type-checks and writes dist/
pnpm lint
pnpm typecheck
pnpm format:check
```

MSW is only loaded when `import.meta.env.DEV` and `VITE_MOCK=1`, so it is never part of `dist/`.
