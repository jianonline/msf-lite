import { api } from "@/lib/api";

/**
 * Prime the HttpOnly /ui auth cookie via POST /api/v1/ui/session and then open
 * Zashboard in a new tab so unauthenticated /ui requests never leak controller
 * secrets while logged-in admins still get one-click auto-login.
 */
export async function openZashboard(targetUrl = "/ui/"): Promise<void> {
  const popup = typeof window !== "undefined" ? window.open("about:blank", "_blank") : null;
  try {
    await api("/api/v1/ui/session", { method: "POST" });
  } catch {
    // Still open Zashboard even if session priming fails (e.g. passwordless mode or read-only user).
  }
  if (popup && !popup.closed) {
    popup.opener = null;
    popup.location.href = targetUrl;
    return;
  }
  if (typeof window !== "undefined") {
    window.open(targetUrl, "_blank", "noopener,noreferrer");
  }
}
