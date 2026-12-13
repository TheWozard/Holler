# Holler

Live transcription that anyone in the room can read on their own phone.

A host starts a session and streams audio from their device to a transcription
provider. Holler shows a QR code. Anyone who scans it joins the session and sees the
transcript live in their browser, with no app install and no account.

The name is Appalachian for a small valley, and for calling out so everyone can hear.

## How it works (planned)

![Holler's architecture: the host's and viewers' browsers reach the Holler stack through Caddy, which balances them across copies of holler (app and API) and Centrifugo (WebSockets, backed by Redis). Dashed boxes mark the parts that can be swapped for cloud services: the load balancer (Caddy) and the pub/sub backend (Centrifugo and Redis). holler and Centrifugo scale out by adding copies. Two external providers sit beside holler: the OIDC provider that signs hosts in (Pocket ID in the demo), and the browser speech service the host's browser sends audio to.](docs/diagrams/architecture.svg)

1. **Host signs in and starts a session.** The host's device captures audio from its
   own microphone and transcribes it. v1 uses the browser's own speech recognition
   (Chrome and Safari), or placeholder text for demos.
2. **Host shares a QR code.** It holds the join link,
   `https://<holler-host>/j/<id>#<key>`. The key is made on the host's device, and
   browsers never send the part after `#` to a server.
3. **Viewers scan and join.** The viewer page subscribes to the session through a
   relay server (Centrifugo). Viewers don't sign in.
4. **The transcript streams to viewers.** The host encrypts each transcript update
   and publishes it to the relay, which sends it to every viewer. Only devices with
   the link can decrypt it. Our servers can't read it.

## Run the demo locally

The demo runs in Docker at `http://localhost:8088`. Browsers treat `localhost` as
secure, so it needs no certificate.

### Requirements

- **Docker** with Compose v2 (Docker Desktop, or Docker Engine with the Compose
  plugin). Everything runs in containers.
- **[just](https://github.com/casey/just)**, which runs the project's commands.
- **openssl**, **curl** and **jq**, used by the setup scripts. macOS has the first two;
  `brew install just jq` covers the rest.
- **Chrome or Safari** to transcribe speech. Other browsers, such as Firefox, Vivaldi
  and Brave, can still host with demo text and can always view.

### First run

1. **Create `.env`** with fresh keys for your machine. It's never committed.

   ```sh
   just keys
   ```

2. **Start the stack**: Caddy, holler, Centrifugo, Redis and Pocket ID. The first run
   builds the holler image, then creates two test accounts in Pocket ID, `admin` and
   `user`, and Holler's sign-in client.

   ```sh
   just up
   ```

### Host a session

1. **Sign in to Pocket ID.** The test accounts have no passkeys, so get a one-time
   link. It works once, for an hour.

   ```sh
   just login admin
   ```

   Open the link, choose **Sign in** and **Don't stay signed in**. Pocket ID then
   offers to add a passkey, which you can skip.

2. **Open Holler** at <http://localhost:8088> and choose **Sign in**. Pocket ID sends
   you back signed in as the test account (if it asks, continue to Holler).
3. **Start a session.** Pick **Browser speech recognition** to transcribe your
   microphone (allow it when the browser asks), or **Demo text** for placeholder text.
4. **Join as a viewer.** Open the join link from the host page in another browser
   window. Phones can't use `localhost`: see
   [Testing with real phones](docs/architecture.md#development).

Stop everything with `just down`. Your accounts and keys are kept for next time.

### Developing

`just dev` runs holler with `go run` and the web app with Vite's hot reload, at
<http://localhost:8080>. It needs **Go 1.26** and **Node 26**; install the web app's
packages once with `cd web && npm ci`. Stop `just up` first: both use the same
containers. Sign-in works the same way, with `just login admin`.

The other commands, including the tests, are listed in [AGENTS.md](AGENTS.md#commands).

## Scope

- **First:** a progressive web app (PWA) for both host and viewer, served by a small
  Go server.
- **Later:** native apps.

## Docs

- [Architecture](docs/architecture.md): the parts, the tech stack, and how they run
- [Data model](docs/data-model.md): sessions, the transcript, and message formats
- [Considerations](docs/considerations.md): options we looked at and didn't choose
- [V1 plan](docs/plan.md): build steps and the tests for each
- [Fast follow](docs/fast-follow.md): features planned right after the v1 demo
- [Infrastructure ideas](docs/infrastructure.md): ideas for scaling and cutting costs
  later, not part of v1

## Status

Building the v1 demo. The docs above describe it, and [the plan](docs/plan.md) tracks
the steps.

## Contributing

Not accepting outside contributions yet. Issues and ideas are welcome.

## License

Holler is open source under the [GNU Affero General Public License v3.0](LICENSE)
(`AGPL-3.0-only`). You can run, study, change and share it. If you run a changed
version as a service for others, you must offer them its source code.
