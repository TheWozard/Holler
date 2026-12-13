# Holler

Live transcription that anyone in the room can read on their own phone.

A host starts a session and streams audio from their device to a transcription
provider. Holler shows a QR code. Anyone who scans it joins the session and sees the
transcript live in their browser, with no app install and no account.

The name is Appalachian for a small valley, and for calling out so everyone can hear.

## How it works (planned)

![Holler's architecture: the host's and viewers' browsers reach the Holler stack through Caddy, which balances them across copies of holler (app and API) and Centrifugo (WebSockets, backed by Redis). holler and Centrifugo scale out by adding copies. Two external providers sit beside holler: the OIDC provider that signs hosts in (Pocket ID in the demo), and the browser speech service the host's browser sends audio to.](docs/diagrams/architecture.svg)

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
