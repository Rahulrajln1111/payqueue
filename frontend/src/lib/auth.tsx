import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { api, tokenStore, userCache } from "./api";
import type { User } from "./types";

interface AuthValue {
  user: User | null;
  token: string | null;
  ready: boolean;
  authOpen: boolean;
  openAuth: () => void;
  closeAuth: () => void;
  login: (email: string, password: string) => Promise<User>;
  register: (input: {
    email: string;
    password: string;
    full_name: string;
    phone?: string;
  }) => Promise<User>;
  logout: () => void;
}

const AuthContext = createContext<AuthValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(() => userCache.get());
  const [token, setToken] = useState<string | null>(() => tokenStore.get());
  const [ready, setReady] = useState(false);
  const [authOpen, setAuthOpen] = useState(false);

  useEffect(() => {
    let alive = true;
    if (!token) {
      setUser(null);
      setReady(true);
      return;
    }
    api
      .me()
      .then((res) => {
        if (!alive) return;
        setUser(res.user);
        userCache.set(res.user);
      })
      .catch(() => {
        if (!alive) return;
        tokenStore.set(null);
        userCache.set(null);
        setToken(null);
        setUser(null);
      })
      .finally(() => {
        if (alive) setReady(true);
      });
    return () => {
      alive = false;
    };
  }, [token]);

  const applySession = useCallback((nextToken: string, nextUser: User) => {
    tokenStore.set(nextToken);
    userCache.set(nextUser);
    setToken(nextToken);
    setUser(nextUser);
    setReady(true);
    setAuthOpen(false);
  }, []);

  const login = useCallback(
    async (email: string, password: string) => {
      const res = await api.login({ email, password });
      applySession(res.token, res.user);
      return res.user;
    },
    [applySession],
  );

  const register = useCallback(
    async (input: { email: string; password: string; full_name: string; phone?: string }) => {
      const res = await api.register(input);
      applySession(res.token, res.user);
      return res.user;
    },
    [applySession],
  );

  const logout = useCallback(() => {
    tokenStore.set(null);
    userCache.set(null);
    setToken(null);
    setUser(null);
  }, []);

  const value = useMemo<AuthValue>(
    () => ({
      user,
      token,
      ready,
      authOpen,
      openAuth: () => setAuthOpen(true),
      closeAuth: () => setAuthOpen(false),
      login,
      register,
      logout,
    }),
    [user, token, ready, authOpen, login, register, logout],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth must be used inside AuthProvider");
  return ctx;
}
