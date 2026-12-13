import tailwindcss from "@tailwindcss/vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import { configDefaults, defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [tailwindcss(), svelte()],
  server: {
    // In dev, the browser talks to holler, which proxies the app from here.
    // Only holler needs to reach this server.
    host: "127.0.0.1",
    port: 5173,
    strictPort: true,
  },
  test: {
    include: ["src/**/*.test.ts"],
    // These need the integration stack: vitest.compose.config.ts runs them.
    exclude: [...configDefaults.exclude, "src/**/*.compose.test.ts"],
    passWithNoTests: true,
  },
});
