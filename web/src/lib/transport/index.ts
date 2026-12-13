// Backend-neutral transport code. Adapters live in subfolders: centrifugo/
// (the real backend) and memory/ (an in-memory pair for tests). Only
// centrifugo/ imports the Centrifugo client.

export { PublishQueue, DEFAULT_BACKOFF, backoffDelay, type Backoff, type Outcome } from "./queue";
export { StateReporter } from "./state";
