import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { api, clearSession, getRefreshToken, getToken, setSession } from "@/lib/api";

export interface CurrentUser {
  id?: number | string;
  username: string;
  role?: string;
  email?: string;
  display_name?: string;
  is_active?: boolean;
}

export type ProxyCore = "mihomo" | "singbox";

export function normalizeProxyCore(value: unknown): ProxyCore {
  const raw = String(value ?? "").trim().toLowerCase();
  if (raw === "singbox" || raw === "sing-box") {
    return "singbox";
  }
  return "mihomo";
}

interface AuthContextValue {
  loading: boolean;
  initialized: boolean | null;
  initializationError: string | null;
  setupNeedsRecovery: boolean;
  setupDownloadComponents: string[];
  proxyCore: ProxyCore;
  setProxyCore: (core: ProxyCore) => void;
  user: CurrentUser | null;
  refresh: () => Promise<void>;
  login: (username: string, password: string) => Promise<CurrentUser>;
  logout: () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [loading, setLoading] = useState(true);
  const [initialized, setInitialized] = useState<boolean | null>(null);
  const [initializationError, setInitializationError] = useState<string | null>(null);
  const [setupNeedsRecovery, setSetupNeedsRecovery] = useState(false);
  const [setupDownloadComponents, setSetupDownloadComponents] = useState<string[]>([]);
  const [proxyCore, setProxyCoreState] = useState<ProxyCore>("mihomo");
  const [user, setUser] = useState<CurrentUser | null>(null);
  const refreshSeqRef = useRef(0);

  const setProxyCore = useCallback((core: ProxyCore) => {
    setProxyCoreState(normalizeProxyCore(core));
  }, []);

  const refresh = useCallback(async () => {
    const seq = ++refreshSeqRef.current;
    setLoading(true);
    setInitialized(null);
    setInitializationError(null);
    try {
      const setup = await api<any>("/api/v1/setup/check", { skipAuth: true });
      if (seq !== refreshSeqRef.current) return;
      if (typeof setup?.is_initialized !== "boolean") {
        throw new Error("初始化状态响应无效");
      }
      const ready = setup.is_initialized;
      const components = Array.isArray(setup?.download_component)
        ? setup.download_component.map((item: unknown) => String(item)).filter(Boolean)
        : [];
      setInitialized(ready);
      setSetupNeedsRecovery(Boolean(setup?.needs_recovery || setup?.needs_download));
      setSetupDownloadComponents(components);
      setProxyCoreState(normalizeProxyCore(setup?.proxy_core ?? setup?.existing_config?.proxy_core ?? setup?.existing_config?.proxyCore));
      if (!ready) {
        setUser(null);
        return;
      }

      try {
        const hasToken = Boolean(getToken());
        const me = await api<any>("/api/v1/auth/me", { skipAuth: !hasToken });
        if (seq !== refreshSeqRef.current) return;
        setUser(me.user || me.data || null);
      } catch (error) {
        if (seq !== refreshSeqRef.current) return;
        // An expired/invalid token or disabled passwordless access means the user must log in.
        if (getToken()) {
          console.warn("Failed to restore authenticated session:", error);
        }
        setUser(null);
      }
    } catch (error) {
      if (seq !== refreshSeqRef.current) return;
      const message = error instanceof Error ? error.message : "无法确认系统初始化状态";
      setInitialized(null);
      setInitializationError(message);
      setSetupNeedsRecovery(false);
      setSetupDownloadComponents([]);
      setUser(null);
    } finally {
      if (seq === refreshSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    void refresh();
    const onExpired = () => {
      refreshSeqRef.current += 1;
      setUser(null);
    };
    window.addEventListener("msf-auth-expired", onExpired);
    return () => window.removeEventListener("msf-auth-expired", onExpired);
  }, [refresh]);

  const login = useCallback(async (username: string, password: string) => {
    const payload = await api<any>("/api/v1/auth/login", {
      method: "POST",
      body: JSON.stringify({ username, password }),
      skipAuth: true,
    });
    refreshSeqRef.current += 1;
    setSession(payload.token, payload.refresh_token);
    const nextUser = payload.user || payload.data?.user || { username };
    setUser(nextUser);
    setInitialized(true);
    setSetupNeedsRecovery(false);
    setSetupDownloadComponents([]);
    setLoading(false);
    return nextUser;
  }, []);

  const logout = useCallback(() => {
    refreshSeqRef.current += 1;
    const token = getToken();
    const refreshToken = getRefreshToken();
    clearSession();
    setUser(null);
    setLoading(false);
    if (typeof fetch !== "undefined" && (token || refreshToken)) {
      const headers: Record<string, string> = { "Content-Type": "application/json" };
      if (token) headers.Authorization = `Bearer ${token}`;
      void fetch("/api/v1/auth/logout", {
        method: "POST",
        headers,
        body: JSON.stringify(refreshToken ? { refresh_token: refreshToken } : {}),
        credentials: "same-origin",
      }).catch(() => undefined);
    }
  }, []);

  const value = useMemo(
    () => ({
      loading,
      initialized,
      initializationError,
      setupNeedsRecovery,
      setupDownloadComponents,
      proxyCore,
      setProxyCore,
      user,
      refresh,
      login,
      logout,
    }),
    [loading, initialized, initializationError, setupNeedsRecovery, setupDownloadComponents, proxyCore, setProxyCore, user, refresh, login, logout]
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const value = useContext(AuthContext);
  if (!value) {
    throw new Error("useAuth must be used inside AuthProvider");
  }
  return value;
}
