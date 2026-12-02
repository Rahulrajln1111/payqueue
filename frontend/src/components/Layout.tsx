import { useCallback, useEffect, useRef, useState } from "react";
import { Link, NavLink, Outlet, useLocation } from "react-router-dom";
import { api } from "../lib/api";
import { useAuth } from "../lib/auth";
import { initials } from "../lib/format";
import type { NotificationItem } from "../lib/types";
import { BellIcon, BusIcon, ChevronDownIcon, TicketIcon } from "./Icons";

function navClass({ isActive }: { isActive: boolean }) {
  return isActive ? "nav-link is-active" : "nav-link";
}

export function Layout() {
  const { user, logout, openAuth } = useAuth();
  const location = useLocation();
  const [menuOpen, setMenuOpen] = useState(false);
  const [notifOpen, setNotifOpen] = useState(false);
  const [notifications, setNotifications] = useState<NotificationItem[]>([]);
  const [unread, setUnread] = useState(0);
  const bellRef = useRef<HTMLDivElement | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);

  const refreshNotifications = useCallback(async () => {
    if (!user) return;
    try {
      const res = await api.notifications();
      setNotifications(res.notifications);
      setUnread(res.unread);
    } catch {
      /* notifications are best-effort */
    }
  }, [user]);

  useEffect(() => {
    void refreshNotifications();
    const timer = window.setInterval(() => void refreshNotifications(), 30000);
    return () => window.clearInterval(timer);
  }, [refreshNotifications]);

  useEffect(() => {
    setNotifOpen(false);
    setMenuOpen(false);
  }, [location.pathname]);

  useEffect(() => {
    const onClick = (event: MouseEvent) => {
      const target = event.target as Node;
      if (bellRef.current && !bellRef.current.contains(target)) setNotifOpen(false);
      if (menuRef.current && !menuRef.current.contains(target)) setMenuOpen(false);
    };
    document.addEventListener("click", onClick);
    return () => document.removeEventListener("click", onClick);
  }, []);

  const toggleNotifications = async () => {
    const next = !notifOpen;
    setNotifOpen(next);
    setMenuOpen(false);
    if (next) {
      await refreshNotifications();
      try {
        await api.markNotificationsRead();
        setUnread(0);
      } catch {
        /* ignore */
      }
    }
  };

  return (
    <div className="app-shell">
      <header className="site-header">
        <div className="container header-inner">
          <Link to="/" className="brand" aria-label="PayQueue home">
            <span className="brand-mark">
              <BusIcon size={20} />
            </span>
            <span className="brand-text">
              Pay<span>Queue</span>
            </span>
          </Link>

          <nav className="nav-links" aria-label="Primary">
            <NavLink to="/trips" className={navClass}>
              Book a seat
            </NavLink>
            <NavLink to="/bookings" className={navClass}>
              My tickets
            </NavLink>
            {user?.role === "admin" ? (
              <NavLink to="/admin" className={navClass}>
                Ops console
              </NavLink>
            ) : null}
          </nav>

          <div className="header-actions">
            {user ? (
              <>
                <div className="bell-wrap" ref={bellRef}>
                  <button
                    type="button"
                    className={`icon-btn ${notifOpen ? "is-open" : ""}`}
                    aria-label={`Notifications${unread > 0 ? `, ${unread} unread` : ""}`}
                    aria-expanded={notifOpen}
                    onClick={() => void toggleNotifications()}
                  >
                    <BellIcon size={18} />
                    {unread > 0 ? <span className="unread-dot">{unread > 9 ? "9+" : unread}</span> : null}
                  </button>
                  {notifOpen ? (
                    <div className="dropdown notifications-dropdown">
                      <div className="dropdown-head">
                        <strong>Notifications</strong>
                        <span className="muted small">Live booking events</span>
                      </div>
                      {notifications.length === 0 ? (
                        <p className="dropdown-empty">Nothing yet. Join a sale to get alerts.</p>
                      ) : (
                        <ul className="notification-list">
                          {notifications.map((item) => (
                            <li key={item.id} className={item.read_at ? "" : "is-unread"}>
                              <strong>{item.title}</strong>
                              <p>{item.body}</p>
                              <span className="muted small">
                                {new Date(item.created_at).toLocaleString("en-IN", {
                                  day: "numeric",
                                  month: "short",
                                  hour: "2-digit",
                                  minute: "2-digit",
                                })}
                              </span>
                            </li>
                          ))}
                        </ul>
                      )}
                    </div>
                  ) : null}
                </div>

                <div className="user-wrap" ref={menuRef}>
                  <button
                    type="button"
                    className="user-chip"
                    aria-expanded={menuOpen}
                    onClick={() => {
                      setMenuOpen((value) => !value);
                      setNotifOpen(false);
                    }}
                  >
                    <span className="avatar">{initials(user.full_name)}</span>
                    <span className="user-name">{user.full_name.split(" ")[0]}</span>
                    <ChevronDownIcon size={14} />
                  </button>
                  {menuOpen ? (
                    <div className="dropdown user-dropdown">
                      <div className="dropdown-head">
                        <strong>{user.full_name}</strong>
                        <span className="muted small">{user.email}</span>
                      </div>
                      <Link to="/bookings" className="dropdown-item">
                        <TicketIcon size={16} /> My tickets
                      </Link>
                      {user.role === "admin" ? (
                        <Link to="/admin" className="dropdown-item">
                          <BellIcon size={16} /> Ops console
                        </Link>
                      ) : null}
                      <button type="button" className="dropdown-item danger" onClick={logout}>
                        Sign out
                      </button>
                    </div>
                  ) : null}
                </div>
              </>
            ) : (
              <button type="button" className="btn btn-primary btn-sm" onClick={openAuth}>
                Sign in
              </button>
            )}
          </div>
        </div>
      </header>

      <main className="site-main">
        <Outlet />
      </main>

      <footer className="site-footer">
        <div className="container footer-inner">
          <div className="footer-brand">
            <span className="brand-mark small">
              <BusIcon size={16} />
            </span>
            <div>
              <strong>PayQueue</strong>
              <p className="muted small">
                High-demand bus booking with a fair payment queue. Go · PostgreSQL · Redis · React.
              </p>
            </div>
          </div>
          <div className="footer-links">
            <Link to="/trips">Book a seat</Link>
            <Link to="/bookings">My tickets</Link>
            <Link to="/admin">Ops console</Link>
          </div>
        </div>
      </footer>
    </div>
  );
}
