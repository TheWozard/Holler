// What vitest.compose.config.ts provides to *.compose.test.ts.

import "vitest";

declare module "vitest" {
  export interface ProvidedContext {
    compose: {
      /** Each holler copy, e.g. http://127.0.0.1:32768. */
      hollerUrls: string[];
      /** Each Centrifugo node's WebSocket endpoint. */
      centrifugoUrls: string[];
      /** HOLLER_PUBLIC_URL: browsers send its origin, and holler checks it. */
      publicUrl: string;
      /** "<name>=<value>" for a signed-in test host. */
      loginCookie: string;
    };
  }
}
