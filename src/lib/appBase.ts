import { tr } from "../i18n/index.ts";

/**
 * The complete console is mounted below /console/ in production while the
 * upstream root deployment and demo remain supported. Keep every logical URL
 * rooted at "/" and translate it only at the browser boundary.
 */
const CONSOLE_BASE = "/console";
const READ_ONLY_POST_PATHS = new Set([
  "/api/v1/speedtest",
  "/api/v1/speedtest/upload",
  "/api/v1/proxy-speedtest",
  "/api/v1/lan-speed/up",
  "/api/v1/speed-history",
  "/api/v1/ping",
]);

export function isConsoleEntry(): boolean {
  if (typeof window === "undefined") return false;
  const path = window.location?.pathname;
  return typeof path === "string" && (path === CONSOLE_BASE || path.startsWith(`${CONSOLE_BASE}/`));
}

export function appUrl(path: string): string {
  if (!isConsoleEntry() || !path.startsWith("/") || path.startsWith("//")) return path;
  if (path === CONSOLE_BASE || path.startsWith(`${CONSOLE_BASE}/`)) return path;
  return `${CONSOLE_BASE}${path}`;
}

export function stripAppBase(pathname: string): string {
  if (pathname === CONSOLE_BASE) return "/";
  if (pathname.startsWith(`${CONSOLE_BASE}/`)) return pathname.slice(CONSOLE_BASE.length) || "/";
  return pathname;
}

/**
 * Requests which are safe in the permanently read-only console. Manual speed
 * tests are the only state-changing browser workflows retained by the fork.
 */
export function allowedConsoleMethod(path: string, method: string): boolean {
  const verb = method.toUpperCase();
  if (verb === "GET" || verb === "HEAD") return true;
  if (verb !== "POST") return false;
  const pathname = path.split(/[?#]/, 1)[0];
  return READ_ONLY_POST_PATHS.has(pathname);
}

export function readOnlyDeniedResponse(): Response {
  return Response.json(
    { ok: false, error: tr("只读控制台不允许修改网关配置") },
    { status: 403, headers: { "Cache-Control": "no-store" } },
  );
}
