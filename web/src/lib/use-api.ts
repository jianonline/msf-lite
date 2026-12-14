import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "@/lib/api";

export interface QueryState<T> {
  data: T | null;
  error: string;
  loading: boolean;
  reload: () => Promise<T | null>;
}

export function useApiQuery<T = any>(
  loader: () => Promise<T>,
  deps: unknown[] = [],
  intervalMs = 0,
  enabled = true
): QueryState<T> {
  const mounted = useRef(true);
  const requestSeq = useRef(0);
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  const reload = useCallback(async () => {
    const seq = ++requestSeq.current;
    setLoading(true);
    try {
      const next = await loader();
      if (mounted.current && seq === requestSeq.current) {
        setData(next);
        setError("");
      }
      return next;
    } catch (err) {
      if (mounted.current && seq === requestSeq.current) {
        setError(err instanceof Error ? err.message : String(err));
      }
      return null;
    } finally {
      if (mounted.current && seq === requestSeq.current) setLoading(false);
    }
  }, deps);

  useEffect(() => {
    mounted.current = true;
    if (!enabled) { setLoading(false); return () => { mounted.current = false; }; }
    void reload();
    if (!intervalMs) {
      return () => {
        mounted.current = false;
      };
    }
    const id = window.setInterval(() => {
      if (typeof document !== "undefined" && document.visibilityState !== "visible") return;
      void reload();
    }, intervalMs);
    const onVisibility = () => {
      if (document.visibilityState === "visible") void reload();
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibility);
    }
    return () => {
      mounted.current = false;
      window.clearInterval(id);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibility);
      }
    };
  }, [reload, intervalMs, enabled]);

  return { data, error, loading, reload };
}

export function useApiPath<T = any>(path: string, deps: unknown[] = [], intervalMs = 0, enabled = true) {
  return useApiQuery<T>(() => api<T>(path), [path, ...deps], intervalMs, enabled);
}
