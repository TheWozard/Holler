// Vitest config for the tests that need the integration stack running
// (*.compose.test.ts). Run them with `just test-centrifugo`, which starts
// holler, Centrifugo and Redis and sets the variables below.

import { defineConfig } from "vitest/config";

function need(name: string): string {
  const v = process.env[name];
  if (!v) throw new Error(`${name} is not set: run these tests with \`just test-centrifugo\``);
  return v;
}

const list = (name: string) => need(name).split(",").filter(Boolean);

export default defineConfig({
  test: {
    include: ["src/**/*.compose.test.ts"],
    testTimeout: 30_000,
    provide: {
      compose: {
        hollerUrls: list("HOLLER_URLS"),
        centrifugoUrls: list("CENTRIFUGO_WS_URLS"),
        publicUrl: need("HOLLER_PUBLIC_URL"),
        loginCookie: need("HOLLER_TEST_LOGIN_COOKIE"),
      },
    },
  },
});
