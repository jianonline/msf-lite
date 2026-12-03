"use client";

import { useEffect, useState } from "react";
import { getToken } from "@/lib/api";

export interface MihomoTrafficSample {
  at: number;
  downloadSpeed: number;
  uploadSpeed: number;
}

interface TrafficStreamState {
  connected: boolean;
  sample: MihomoTrafficSample | null;
}

function numericValue(value: unknown) {
  const numeric = Number(value);
  return Number.isFinite(numeric) ? numeric : 0;
}

/** Subscribe to the same native Mihomo /traffic WebSocket used by Zashboard. */
export function useMihomoTrafficStream() {
  const [state, setState] = useState<TrafficStreamState>({ connected: false, sample: null });

  useEffect(() => {
    let socket: WebSocket | null = null;
    let reconnectTimer = 0;
    let stopped = false;
    let consecutiveFailures = 0;
    const maxRetries = 10;

    const disconnect = () => {
      window.clearTimeout(reconnectTimer);
      reconnectTimer = 0;
      if (socket) {
        const current = socket;
        socket = null;
        current.onopen = null;
        current.onmessage = null;
        current.onerror = null;
        current.onclose = null;
        current.close();
      }
      setState((current) => (current.connected ? { ...current, connected: false } : current));
    };

    const connect = () => {
      if (stopped || socket) return;
      if (typeof document !== "undefined" && document.visibilityState !== "visible") return;
      const token = getToken();
      const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
      const query = token ? `?token=${encodeURIComponent(token)}` : "";
      const url = `${protocol}//${window.location.host}/api/v1/mihomo/controller/traffic${query}`;
      const ws = new WebSocket(url);
      socket = ws;
      ws.onopen = () => {
        if (stopped || socket !== ws) return;
        consecutiveFailures = 0;
        setState((current) => ({ ...current, connected: true }));
      };
      ws.onmessage = (event) => {
        if (stopped || socket !== ws) return;
        try {
          const payload = JSON.parse(String(event.data)) as Record<string, unknown>;
          setState({
            connected: true,
            sample: {
              at: Date.now(),
              downloadSpeed: numericValue(payload.down ?? payload.download),
              uploadSpeed: numericValue(payload.up ?? payload.upload),
            },
          });
        } catch {
          // Ignore malformed frames and keep the last valid sample visible.
        }
      };
      ws.onerror = () => ws.close();
      ws.onclose = () => {
        if (socket === ws) socket = null;
        if (stopped) return;
        setState({ connected: false, sample: null });
        consecutiveFailures += 1;
        if (consecutiveFailures > maxRetries) return;
        if (typeof document === "undefined" || document.visibilityState === "visible") {
          const delay = Math.min(30000, 2000 * Math.pow(2, consecutiveFailures - 1));
          reconnectTimer = window.setTimeout(connect, delay);
        }
      };
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        consecutiveFailures = 0;
        connect();
      } else {
        disconnect();
      }
    };

    const onAuthExpired = () => {
      stopped = true;
      disconnect();
    };

    connect();
    document.addEventListener("visibilitychange", onVisibilityChange);
    window.addEventListener("msf-auth-expired", onAuthExpired);
    return () => {
      stopped = true;
      document.removeEventListener("visibilitychange", onVisibilityChange);
      window.removeEventListener("msf-auth-expired", onAuthExpired);
      disconnect();
    };
  }, []);

  return state;
}
