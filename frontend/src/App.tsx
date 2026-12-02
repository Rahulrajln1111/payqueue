import { BrowserRouter, Link, Route, Routes } from "react-router-dom";
import { AuthModal } from "./components/AuthModal";
import { Layout } from "./components/Layout";
import { AuthProvider } from "./lib/auth";
import { ToastProvider } from "./lib/toast";
import { AdminPage } from "./pages/Admin";
import { BookingPage } from "./pages/BookingDetail";
import { BookingsPage } from "./pages/Bookings";
import { HomePage } from "./pages/Home";
import { TripPage } from "./pages/TripDetail";
import { TripsPage } from "./pages/Trips";

function NotFoundPage() {
  return (
    <div className="container page">
      <div className="empty-state">
        <span className="eyebrow">404</span>
        <h1>That road doesn't exist</h1>
        <p className="muted">The page may have moved, or the link is incomplete.</p>
        <Link to="/" className="btn btn-primary">
          Back to search
        </Link>
      </div>
    </div>
  );
}

export default function App() {
  return (
    <BrowserRouter>
      <AuthProvider>
        <ToastProvider>
          <Routes>
            <Route element={<Layout />}>
              <Route index element={<HomePage />} />
              <Route path="trips" element={<TripsPage />} />
              <Route path="trips/:tripId" element={<TripPage />} />
              <Route path="bookings" element={<BookingsPage />} />
              <Route path="bookings/:bookingId" element={<BookingPage />} />
              <Route path="admin" element={<AdminPage />} />
              <Route path="*" element={<NotFoundPage />} />
            </Route>
          </Routes>
          <AuthModal />
        </ToastProvider>
      </AuthProvider>
    </BrowserRouter>
  );
}
