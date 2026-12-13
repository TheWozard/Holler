# AGENTS.md

Guidance for coding agents working in this repository. People are welcome to read it
too.

## Project

Holler is live transcription that anyone in the room can read on their phone. A
signed-in host starts a session, Holler shows a QR code, and viewers read the
transcript live in the browser.

Read these before changing anything:

- [docs/architecture.md](docs/architecture.md): components, tech stack, scaling,
  deployment
- [docs/data-model.md](docs/data-model.md): sessions, segments, messages, encryption,
  Centrifugo setup
- [docs/plan.md](docs/plan.md): the v1 build steps and the tests each one needs
- [docs/considerations.md](docs/considerations.md): options already ruled out. Don't
  reintroduce them without discussion
- [docs/fast-follow.md](docs/fast-follow.md): features planned after v1. Don't build
  them as part of v1
- [docs/infrastructure.md](docs/infrastructure.md): ideas for scaling and cost later.
  Not part of v1, but don't make changes that would rule them out

**Status:** building v1. The repo skeleton and CI (`docs/plan.md` step 1) are in
place; work follows the steps in `docs/plan.md`.

## Layout

```
web/        Svelte 5 + TypeScript PWA (host and viewer views)
server/     Go service "holler" (serves the app, sign-in, session API, publishes for hosts)
deploy/     Caddy and Centrifugo config
scripts/    dev key generation, image pin check
tools/      load-test tool (planned)
docs/       design docs
```

## Commands

| Task | Command |
|---|---|
| Generate dev keys (once; writes `.env`) | `just keys` |
| Start everything for development | `just dev` |
| All tests that need no running services | `just test` |
| Go tests | `just test-go` (`cd server && go test -race ./...`) |
| Web unit tests | `just test-web` (`cd web && npm test`) |
| Type checks | `just check` (`cd web && npm run check`) |
| Integration tests: Centrifugo's config and the transport contract against holler, Centrifugo and Redis (Docker) | `just test-centrifugo` (stop with `just test-centrifugo-down`) |
| Edge proxy tests: whole stack, two copies of each (Docker) | `just test-edge` (`EDGE_LONG=1` adds a 10-minute test; stop with `just test-edge-down`) |
| gofmt and go vet | `just lint` |
| Image pins | `just check-images` |
| Export Caddy's local certificate to trust (for passkeys at `https://auth.localhost:8443`) | `just local-ca` |
| Whole system in Docker, waits for healthy; locally, seeds Pocket ID test accounts | `just up` (add `--scale holler=2 --scale centrifugo=2`) |
| One-time sign-in link for a test account (`admin`, `user`) | `just login admin` |
| Render the README's architecture diagram from `docs/diagrams/architecture.excalidraw` (edit it in Excalidraw or its VS Code extension; needs the Excalidraw CLI) | `just diagram` |
| End-to-end tests: Playwright, phone screen, whole stack with two copies of each (Docker) | `just e2e` (stop with `just e2e-down`; needs `cd web && npx playwright install chromium` once) |

Run the tests for the area you changed before saying a task is done.

## Ground rules

These come from the design. Breaking one is a bug, even if tests pass.

- **The front end stays minimal.** Effort goes into a secure, stable, scalable
  backend.
- **Transcripts are end-to-end encrypted.** Only `web/src/lib/crypto/` touches the
  session key. Transports and servers handle `WireMessage`s only. Never log, store or
  send `location.href` or the URL fragment.
- **Only the host publishes.** Every permission rule needs a negative test: someone
  else tries and is refused.
- **No state in server memory.** holler and Centrifugo run as several copies. Anything
  stateful goes in shared storage (Redis now, Postgres later), never in a process.
- **holler never reads transcripts** and never receives the encryption key.
- **Image versions are pinned exactly** in `docker-compose.yml`. No `latest`, no
  major-only tags.
- **Backend-specific code stays behind the transport interfaces.** Only
  `web/src/lib/transport/centrifugo/` imports the Centrifugo client.

## License

Holler is `AGPL-3.0-only` (see [LICENSE](LICENSE)). The code is open source; the
hosted service is the business.

- No per-file license headers: the LICENSE file covers the whole repo.
- New dependencies must have a license compatible with AGPL-3.0: MIT, BSD, ISC,
  Apache-2.0, MPL-2.0, LGPL, GPL-3.0 or AGPL-3.0. Ask before adding anything else, and
  never add GPL-2.0-only code.
- Separate services we only run, such as Redis, Centrifugo and Pocket ID, aren't
  linked into our code, so their licenses don't affect ours.

## Security

- Never commit secrets: `.env`, private keys and certificates are ignored. Put
  example values in `.env.example`.
- Don't put keys, tokens, cookies or transcript text in logs, test fixtures or error
  messages.
- Treat everything a host publishes as untrusted on the viewer: render as text, never
  as HTML.
- Report a security concern in your summary even if it's outside the task.

## Code style

- **Go:** `gofmt` and `go vet` clean. Standard library first; dependencies are listed
  in the tech stack. Errors are wrapped with context, never ignored.
- **TypeScript:** strict mode. Shared types live in `web/src/lib/protocol/`. No `any`.
- **Svelte:** Svelte 5 runes. Stock daisyUI components; no custom design work.
- Keep docs in step: if a change alters behavior described in `docs/`, update the doc
  in the same change.

## Commits

Use [Conventional Commits](https://www.conventionalcommits.org/):

```
<type>(<scope>): <summary>

<body: what changed and why>

<footer: BREAKING CHANGE: …, Refs: …>
```

**Types:** `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`,
`style`, `revert`.

**Scopes:** `web`, `server`, `auth`, `api`, `crypto`, `transport`, `centrifugo`,
`caddy`, `deploy`, `loadtest`, `docs`. Leave the scope out if none fits.

**Rules:**

- Summary in the imperative mood, lowercase, no period, 72 characters at most:
  `feat(auth): check nonce in oidc callback`.
- The body says why, not just what. Wrap it at 72 characters.
- One logical change per commit. Tests go in the same commit as the code they cover.
- Mark breaking changes with `!` after the type or scope, and a `BREAKING CHANGE:`
  footer. A change to the message protocol (`v`) or to the session API counts.
- Every commit builds and passes tests.
- No attribution trailers such as `Co-Authored-By` for agents or tools.

**Agents:** don't commit, amend, rebase or push unless asked. Before committing,
propose the message and wait for confirmation.

Examples:

```
feat(crypto): seal and open messages with aes-256-gcm

Binds each message to its session with the AAD holler:1:<sessionId>,
so a message copied from another session fails to decrypt.
```

```
fix(centrifugo)!: refuse presence requests from viewers

BREAKING CHANGE: anonymous clients can no longer call presence on seg:
channels. The host gets the viewer count from holler instead.
```

## Pull requests

- Pull request titles follow the commit format.
- A pull request names the `docs/plan.md` step it belongs to, and lists the tests that
  cover it.
