import type {
  AuthResponse,
  BookingView,
  CancellationPreview,
  CheckoutSession,
  DemoResetResult,
  Meta,
  NotificationItem,
  Passenger,
  PaymentSettingsUpdate,
  PaymentSettingsView,
  PlatformMetrics,
  QueueStatus,
  Seat,
  Trip,
  TripMetrics,
  User,
} from "./types";

const TOKEN_KEY = "payqueue.token";
const USER_KEY = "payqueue.user";

export const tokenStore = {
  get(): string | null {
    try {
      return window.localStorage.getItem(TOKEN_KEY);
    } catch {
      return null;
    }
  },
  set(token: string | null): void {
    try {
      if (token) window.localStorage.setItem(TOKEN_KEY, token);
      else window.localStorage.removeItem(TOKEN_KEY);
    } catch {
      /* storage may be blocked; the in-memory session still works */
    }
  },
};

export const userCache = {
  get(): User | null {
    try {
      const raw = window.localStorage.getItem(USER_KEY);
      return raw ? (JSON.parse(raw) as User) : null;
    } catch {
      return null;
    }
  },
  set(user: User | null): void {
    try {
      if (user) window.localStorage.setItem(USER_KEY, JSON.stringify(user));
      else window.localStorage.removeItem(USER_KEY);
    } catch {
      /* ignore */
    }
  },
};

export class ApiError extends Error {
  status: number;
  code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

type Query = Record<string, string | number | undefined>;

function qs(params: Query): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== "") search.set(key, String(value));
  }
  const out = search.toString();
  return out ? `?${out}` : "";
}

async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  extraHeaders?: Record<string, string>,
): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json", ...extraHeaders };
  const token = tokenStore.get();
  if (token) headers.Authorization = `Bearer ${token}`;

  let payload: BodyInit | undefined;
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    payload = JSON.stringify(body);
  }

  let res: Response;
  try {
    res = await fetch(path, { method, headers, body: payload });
  } catch {
    throw new ApiError(0, "NETWORK", "The server is unreachable. Check your connection and try again.");
  }

  const text = await res.text();
  let data: unknown = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }

  if (!res.ok) {
    const envelope = data as { error?: { code?: string; message?: string } } | null;
    const code = envelope?.error?.code ?? "REQUEST_FAILED";
    const message = envelope?.error?.message ?? `Request failed (${res.status}).`;
    throw new ApiError(res.status, code, message);
  }
  return data as T;
}

export const api = {
  meta: () => request<Meta>("GET", "/api/v1/meta"),

  register: (body: { email: string; password: string; full_name: string; phone?: string }) =>
    request<AuthResponse>("POST", "/api/v1/auth/register", body),
  login: (body: { email: string; password: string }) =>
    request<AuthResponse>("POST", "/api/v1/auth/login", body),
  me: () => request<{ user: User }>("GET", "/api/v1/auth/me"),

  listTrips: (params: { from?: string; to?: string; date?: string; status?: string } = {}) =>
    request<{ trips: Trip[]; server_time: string }>("GET", `/api/v1/trips${qs(params)}`),
  getTrip: (id: string) =>
    request<{ trip: Trip; seats: Seat[]; server_time: string; gateway: string }>(
      "GET",
      `/api/v1/trips/${encodeURIComponent(id)}`,
    ),

  joinQueue: (
    tripId: string,
    seatIds: string[],
    seatCount: number,
    options?: { boarding_point?: string; dropping_point?: string; passengers?: Passenger[] },
  ) =>
    request<{ queue: QueueStatus }>("POST", `/api/v1/trips/${encodeURIComponent(tripId)}/queue/join`, {
      seat_ids: seatIds,
      seat_count: seatCount,
      boarding_point: options?.boarding_point,
      dropping_point: options?.dropping_point,
      passengers: options?.passengers,
    }),
  queueMe: (tripId: string) =>
    request<{ queue: QueueStatus }>("GET", `/api/v1/trips/${encodeURIComponent(tripId)}/queue/me`),
  leaveQueue: (tripId: string) =>
    request<null>("DELETE", `/api/v1/trips/${encodeURIComponent(tripId)}/queue`),

  listBookings: () => request<{ bookings: BookingView[] }>("GET", "/api/v1/bookings"),
  getBooking: (id: string) => request<BookingView>("GET", `/api/v1/bookings/${encodeURIComponent(id)}`),
  pay: (bookingId: string, idempotencyKey: string) =>
    request<CheckoutSession>("POST", `/api/v1/bookings/${encodeURIComponent(bookingId)}/pay`, undefined, {
      "Idempotency-Key": idempotencyKey,
    }),
  verifyPayment: (
    bookingId: string,
    body: {
      razorpay_order_id?: string;
      razorpay_payment_id?: string;
      razorpay_signature?: string;
      stripe_session_id?: string;
    },
  ) => request<BookingView>("POST", `/api/v1/bookings/${encodeURIComponent(bookingId)}/verify-payment`, body),
  cancelPreview: (bookingId: string, seatIds?: string[]) =>
    request<{ preview: CancellationPreview }>(
      "GET",
      `/api/v1/bookings/${encodeURIComponent(bookingId)}/cancel-preview${qs({
        seat_ids: seatIds && seatIds.length > 0 ? seatIds.join(",") : undefined,
      })}`,
    ),
  cancelBooking: (bookingId: string, body: { seat_ids?: string[]; reason?: string }) =>
    request<BookingView>("POST", `/api/v1/bookings/${encodeURIComponent(bookingId)}/cancel`, body),

  notifications: () =>
    request<{ notifications: NotificationItem[]; unread: number }>("GET", "/api/v1/notifications"),
  markNotificationsRead: () => request<null>("POST", "/api/v1/notifications/read", {}),

  adminOpenSale: (tripId: string) =>
    request<{ trip: Trip }>("POST", `/api/v1/admin/trips/${encodeURIComponent(tripId)}/open`, {}),
  adminTripMetrics: (tripId: string) =>
    request<{ metrics: TripMetrics; server_time: string }>(
      "GET",
      `/api/v1/admin/trips/${encodeURIComponent(tripId)}/metrics`,
    ),
  adminMetrics: () =>
    request<{
      metrics: PlatformMetrics;
      live: { open_sales: number; waiting: number; admitted: number };
      server_time: string;
    }>("GET", "/api/v1/admin/metrics"),
  adminDemoFill: (tripId: string, users: number) =>
    request<{ joined: number; admitted: number }>(
      "POST",
      `/api/v1/admin/trips/${encodeURIComponent(tripId)}/demo-fill`,
      { users },
    ),
  adminResetTripDemo: (tripId: string, fullTripReset = false) =>
    request<DemoResetResult>(
      "POST",
      `/api/v1/admin/trips/${encodeURIComponent(tripId)}/reset-demo`,
      { full_trip_reset: fullTripReset },
    ),
  adminResetAllDemo: () =>
    request<DemoResetResult>("POST", "/api/v1/admin/demo-reset", {}),
  adminGetPaymentSettings: () =>
    request<{ settings: PaymentSettingsView }>("GET", "/api/v1/admin/payment-settings"),
  adminSavePaymentSettings: (body: PaymentSettingsUpdate) =>
    request<{ settings: PaymentSettingsView }>("PUT", "/api/v1/admin/payment-settings", body),
  adminTestPaymentSettings: (body: Partial<PaymentSettingsUpdate>) =>
    request<{ ok: boolean; gateway: string; mode: string; message: string }>(
      "POST",
      "/api/v1/admin/payment-settings/test",
      body,
    ),
};
