# Fast follow

Features planned for right after the v1 demo. The demo proves the core idea: a host
talks, and viewers read along on their phones. These items turn it into something we
can run for customers.

Each entry says what the feature is and why we want it. The design gets worked out
when the feature is picked up. Current choices are in [architecture.md](architecture.md)
and [data-model.md](data-model.md). Options we've ruled out are in
[considerations.md](considerations.md).

---

## 1. Hosting tied to a license

**What:** Only users covered by a customer's license can start a session. A customer,
such as a company, school or event organizer, holds a license. The license sets limits
(number of hosts, sessions at once, session length, viewers, transcription minutes),
and the customer chooses which of its users may host.
**Why:** In v1, anyone the login provider lets sign in can host. That's fine with
Pocket ID, where an admin adds every user, but with a provider like Google it would
mean any Google account. Signing in should only prove who someone is. Whether they
may host, and how much, is a business decision for Holler. This adds the first
database to holler. It has to be shared by every holler instance (Postgres, not
SQLite). It's also why the user ID is `iss` + `sub` from v1: licenses will be tied to
user IDs.

## 2. Managed transcription service

**What:** Offer a managed streaming speech-to-text service as a provider, next to the
browser's own speech recognition (already in v1) and demo text. It uses the host's
microphone. The service's API key stays on the server. The browser gets short-lived
tokens from holler, or holler proxies the audio.
**Why:** Browser speech recognition is free but only works in Chrome and Safari, gives
no control over accuracy, and sends the audio wherever the browser chooses. A managed
service works in every browser, is usually more accurate in noisy rooms, and lets us
choose who hears the audio. The service hears the audio and returns the text, so it
sees the transcript even though our relay can't. Which service we pick matters for
privacy.

## 3. Usage limits and abuse protection

**What:** Rate limits on creating sessions and on viewer connections. Limits on session
length. A cap on how many sessions one host can run at once. (v1 already limits
message size and channels per connection in Centrifugo.)
**Why:** Viewers connect without an account, so anyone can open connections. Once a
paid provider is in, every session minute costs money. Without limits, one bad actor
or a bug can take the service down or run up a bill. Counters are kept in Redis, so
limits hold across every holler and Centrifugo instance.

## 4. Catch-up after reconnect

**What:** A viewer who loses the connection gets the text they missed when it comes
back.
**Why:** Phones drop the connection whenever the screen locks or the viewer switches
apps. In v1 every drop leaves a gap in what they can read, so this will happen to most
viewers, not just a few.

## 5. Full transcript for late joiners

**What:** Someone who joins partway through can scroll back to the start of the
session.
**Why:** People arrive late. Reading what was already said is one of the clearest
reasons to use Holler instead of just listening.

## 6. Host can resume after a reload

**What:** If the host's page reloads or the browser closes the tab, the host can pick
up the same session, with the same link, and viewers stay connected.
**Why:** In v1 a reload ends the session, and viewers would need a new QR code. Phones,
iOS in particular, close background tabs often, so this would happen in real use.

## 7. Viewer access control

**What:** Ways for the host to control who reads along. For example: a join code,
ending a session so its link stops working, switching to a new link if the QR code
leaks, and limiting a session to people from the customer's organization.
**Why:** In v1 anyone with the link can read, and a photo of the QR code posted online
is enough. Some customers will need more control before they can use Holler.

## 8. Saving and exporting transcripts

**What:** After a session ends, the host can download the transcript (text, captions
format, or document) or find it saved in their account. Transcripts are end-to-end
encrypted, so the export is made on the host's device, and any copy saved on our
servers stays encrypted.
**Why:** Notes, minutes and records are often what people want most after a talk. It's
also a natural thing to include in paid plans.

## 9. Translation

**What:** Viewers choose a language and read the transcript translated live.
**Why:** It widens who can follow a talk. Viewers already ignore fields they don't
know, so it can be added without breaking older viewers. To keep encryption end to
end, the host's device would call the translation service, not our servers.

## 10. Speaker labels

**What:** The transcript shows who is speaking ("Speaker 1", or names the host
assigns).
**Why:** Panels, meetings and Q&A are hard to follow without knowing who said what.
`Segment` already has a spot reserved for it.

## 11. Monitoring

**What:** Metrics, logs and alerts for live sessions, connections, errors and provider
usage, without logging transcript text.
**Why:** Once customers rely on Holler during live events, we need to see problems as
they happen. Usage numbers also feed billing and license limits.

## 12. Customer self-service

**What:** A page where a customer manages its own hosts, sees usage against its
license, and handles billing.
**Why:** Section 1 starts with us doing this by hand, which won't scale past a few
customers.
