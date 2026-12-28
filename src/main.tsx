/// <reference types="vite/client" />
import "./index.css";
import { reloadIfIdle, watchPageUpdates } from "./engine/pageUpdate";
import { bootLang } from "./i18n/boot";

window.addEventListener("vite:preloadError", (event) => {
  if (reloadIfIdle()) event.preventDefault();
});

watchPageUpdates();

// Texts are resolved while modules load, so the app may only be imported once the language is set.
void bootLang().then(() => {
  if (import.meta.env.MODE === "console") return import("./console/mount");
  if (import.meta.env.DEV && window.location.pathname.endsWith("/v0-preview.html")) return import("./v0Main");
  return import("./render");
});

if (import.meta.env.MODE !== "console" && import.meta.env.PROD && typeof window !== "undefined" && "serviceWorker" in navigator && window.isSecureContext) {
  window.addEventListener("load", () => {
    navigator.serviceWorker.register("/sw.js").catch((err: unknown) => {
      if (!(err instanceof DOMException && err.name === "AbortError")) {
        console.warn("[main] SW register failed:", err);
      }
    });
  });
}
