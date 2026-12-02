#!/usr/bin/env python3
"""Generates clean, high-DPI explanatory diagrams for the PayQueue presentation."""
import os
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import matplotlib.patches as patches

OUT_DIR = "/home/razz/Desktop/D/Sd/proj/presentation/assets"
os.makedirs(OUT_DIR, exist_ok=True)

plt.rcParams.update({
    "font.family": "DejaVu Sans",
    "figure.dpi": 220,
})


def box(ax, x, y, w, h, title, sub="", fc="#ffffff", ec="#334155", tc="#0f172a", sc="#475569", ts=10, ss=8.2, lw=1.8):
    p = patches.FancyBboxPatch(
        (x, y), w, h,
        boxstyle="round,pad=0.012,rounding_size=0.022",
        facecolor=fc, edgecolor=ec, linewidth=lw,
    )
    ax.add_patch(p)
    if sub:
        ax.text(x + w / 2, y + h * 0.65, title, ha="center", va="center", fontsize=ts, fontweight="bold", color=tc)
        ax.text(x + w / 2, y + h * 0.28, sub, ha="center", va="center", fontsize=ss, color=sc)
    else:
        ax.text(x + w / 2, y + h / 2, title, ha="center", va="center", fontsize=ts, fontweight="bold", color=tc)


def make_dual_queue_diagram():
    fig, ax = plt.subplots(figsize=(9.5, 4.3))
    ax.set_xlim(0, 1)
    ax.set_ylim(0, 1)
    ax.axis("off")

    box(ax, 0.02, 0.56, 0.21, 0.28, "Surge Arrivals\n(N >> S Riders)", "Stamped at LB Ingress\nX-LB-Timestamp-Ns", fc="#eff6ff", ec="#2563eb", tc="#1e3a8a")
    box(ax, 0.28, 0.56, 0.20, 0.28, "Admission\nController", "Single-Writer Lease\nPostgreSQL FOR UPDATE", fc="#eef2ff", ec="#4f46e5", tc="#312e81")

    # Stage 2: Payment Queue (Top Right)
    box(ax, 0.55, 0.60, 0.42, 0.33, "STAGE 2: PAYMENT QUEUE (Cap = S - sold)", "1:1 Bound to HELD Seats · 300s Countdown TTL\n[Seat 1A: Paying]  [Seat 1B: Declined X]  ...  [Seat S]", fc="#dcfce7", ec="#16a34a", tc="#14532d")

    # Stage 1: Waiting Queue (Middle/Bottom)
    box(ax, 0.55, 0.12, 0.42, 0.32, "STAGE 1: WAITING QUEUE (Overflow N - S)", "Redis ZSET (Score = NTP Microseconds) · Zero Seats Held\nHEAD -> [Rider S+1] -> [Rider S+2] -> ... -> [Rider N]", fc="#fef3c7", ec="#d97706", tc="#78350f")

    # Confirmed / Purged (Bottom Left)
    box(ax, 0.02, 0.12, 0.46, 0.28, "Terminal Convergence (ACID PostgreSQL)", "Webhook Paid -> CONFIRMED + PNR Ticket\nWhen Sold == S -> Purge Waiting Queue as SOLD_OUT", fc="#f1f5f9", ec="#0f766e", tc="#134e4a")

    arr_b = dict(arrowstyle="->,head_width=0.3,head_length=0.4", color="#1e40af", lw=2.0)
    arr_g = dict(arrowstyle="->,head_width=0.3,head_length=0.4", color="#15803d", lw=2.0)
    arr_o = dict(arrowstyle="->,head_width=0.3,head_length=0.4", color="#b45309", lw=2.0)
    arr_r = dict(arrowstyle="->,head_width=0.3,head_length=0.4", color="#dc2626", lw=2.0, ls="--")

    lbl_bg = dict(boxstyle="round,pad=0.18", facecolor="#ffffff", edgecolor="none", alpha=0.92)
    ax.annotate("", xy=(0.28, 0.70), xytext=(0.23, 0.70), arrowprops=arr_b)
    ax.annotate("", xy=(0.55, 0.77), xytext=(0.48, 0.75), arrowprops=arr_g)
    ax.text(0.515, 0.81, "First S Riders", ha="center", va="center", fontsize=8, fontweight="bold", color="#15803d", bbox=lbl_bg)

    ax.annotate("", xy=(0.55, 0.28), xytext=(0.48, 0.58), arrowprops=arr_o)
    ax.text(0.505, 0.46, "Overflow", ha="center", va="center", fontsize=8, fontweight="bold", color="#b45309", bbox=lbl_bg)

    ax.annotate("", xy=(0.76, 0.60), xytext=(0.76, 0.44), arrowprops=arr_r)
    ax.text(0.76, 0.52, "Fail / TTL Expire -> Promote HEAD (<1s)", ha="center", va="center", fontsize=8, fontweight="bold", color="#dc2626", bbox=lbl_bg)

    ax.annotate("", xy=(0.25, 0.40), xytext=(0.55, 0.66), arrowprops=dict(arrowstyle="->,head_width=0.3", color="#0f766e", lw=1.8))
    ax.text(0.40, 0.54, "Paid!", ha="center", va="center", fontsize=8.5, fontweight="bold", color="#0f766e", bbox=lbl_bg)

    fig.tight_layout(pad=0.2)
    fig.savefig(os.path.join(OUT_DIR, "fig_dual_queue_slide.png"))
    plt.close(fig)


def make_ntp_fairness_diagram():
    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(9.5, 3.8))
    for ax in (ax1, ax2):
        ax.set_xlim(0, 1)
        ax.set_ylim(0, 1)
        ax.axis("off")

    ax1.set_title("WITHOUT LB NTP Timestamp (Unfair Race!)", fontsize=10.5, fontweight="bold", color="#b91c1c")
    box(ax1, 0.04, 0.65, 0.40, 0.22, "Rider A (Earlier!)", "Arrives t = 10.001 ms\nRouted to busy sys4", fc="#dbeafe", ec="#2563eb")
    box(ax1, 0.04, 0.33, 0.40, 0.22, "Rider B (Later!)", "Arrives t = 10.004 ms\nRouted to fast sys2", fc="#fef3c7", ec="#d97706")
    box(ax1, 0.56, 0.46, 0.40, 0.30, "Redis INCR Order", "1st: Rider B (Token #1)\n2nd: Rider A (Token #2)\nPriority Inversion!", fc="#fee2e2", ec="#dc2626", tc="#991b1b")
    lbl_bg = dict(boxstyle="round,pad=0.15", facecolor="#ffffff", edgecolor="none", alpha=0.92)
    ax1.annotate("", xy=(0.56, 0.56), xytext=(0.44, 0.74), arrowprops=dict(arrowstyle="->", color="#64748b", lw=1.6))
    ax1.text(0.50, 0.72, "+8ms DB", ha="center", va="center", fontsize=7.6, color="#475569", bbox=lbl_bg)
    ax1.annotate("", xy=(0.56, 0.66), xytext=(0.44, 0.44), arrowprops=dict(arrowstyle="->", color="#dc2626", lw=2.0))
    ax1.text(0.50, 0.47, "+1ms DB", ha="center", va="center", fontsize=7.6, color="#dc2626", fontweight="bold", bbox=lbl_bg)
    ax1.text(0.50, 0.14, "Observed in 48-rider burst:\n216 pairwise Redis INCR inversions!", ha="center", fontsize=8.8, fontweight="bold", color="#991b1b",
             bbox=dict(boxstyle="round,pad=0.35", fc="#fef2f2", ec="#fca5a5"))

    ax2.set_title("WITH PayQueue Stratum-1 NTP Stamp (100% Fair!)", fontsize=10.5, fontweight="bold", color="#15803d")
    box(ax2, 0.04, 0.65, 0.42, 0.22, "Rider A @ LB Edge", "Stamped: 10,001 us\n(Slow sys4 +8ms)", fc="#dbeafe", ec="#2563eb")
    box(ax2, 0.04, 0.33, 0.42, 0.22, "Rider B @ LB Edge", "Stamped: 10,004 us\n(Fast sys2 +1ms)", fc="#fef3c7", ec="#d97706")
    box(ax2, 0.56, 0.46, 0.40, 0.30, "Redis ZSET FairScore", "1st: Rider A (10,001)\n2nd: Rider B (10,004)\nExact Arrival FIFO!", fc="#dcfce7", ec="#16a34a", tc="#14532d")
    ax2.annotate("", xy=(0.56, 0.66), xytext=(0.46, 0.75), arrowprops=dict(arrowstyle="->", color="#16a34a", lw=2.0))
    ax2.annotate("", xy=(0.56, 0.55), xytext=(0.46, 0.44), arrowprops=dict(arrowstyle="->", color="#16a34a", lw=1.6))
    ax2.text(0.50, 0.14, "Live 4-VPS Verification:\n216 inversions corrected -> 0 violations!", ha="center", fontsize=8.8, fontweight="bold", color="#14532d",
             bbox=dict(boxstyle="round,pad=0.35", fc="#f0fdf4", ec="#86efac"))

    fig.tight_layout(pad=0.4)
    fig.savefig(os.path.join(OUT_DIR, "fig_ntp_fairness_slide.png"))
    plt.close(fig)


def make_fsm_diagram():
    fig, ax = plt.subplots(figsize=(9.5, 3.6))
    ax.set_xlim(0, 1)
    ax.set_ylim(0, 1)
    ax.axis("off")

    box(ax, 0.02, 0.55, 0.15, 0.24, "QUEUED /\nWAITING", "In Redis ZSET\nNo Seat Locked", fc="#f1f5f9", ec="#64748b", ts=9)
    box(ax, 0.24, 0.55, 0.19, 0.24, "SEAT_HELD", "Seat CAS -> HELD\nHold TTL = 300s", fc="#dbeafe", ec="#2563eb", tc="#1e3a8a", ts=9.5)
    box(ax, 0.50, 0.55, 0.21, 0.24, "PAYMENT_\nPENDING", "Idempotency-Key\nOrder @ PSP", fc="#e0e7ff", ec="#4f46e5", tc="#312e81", ts=9)
    box(ax, 0.79, 0.66, 0.19, 0.24, "CONFIRMED", "Seat -> SOLD\nPNR Issued", fc="#dcfce7", ec="#16a34a", tc="#14532d", ts=9.5)

    box(ax, 0.79, 0.34, 0.19, 0.22, "FAILED", "Declined Webhook\nSeat Released!", fc="#fee2e2", ec="#dc2626", tc="#991b1b", ts=9)
    box(ax, 0.44, 0.08, 0.27, 0.22, "EXPIRED (+ Auto-Refund)", "Sweeper Frees Seat;\nLate Capture -> Refunded!", fc="#ffedd5", ec="#ea580c", tc="#9a3412", ts=8.8)
    box(ax, 0.04, 0.08, 0.26, 0.22, "SOLD_OUT / CANCELLED", "Purged When Sold == S\nor User Leaves Queue", fc="#f8fafc", ec="#475569", ts=8.5)

    lbl_bg = dict(boxstyle="round,pad=0.15", facecolor="#ffffff", edgecolor="none", alpha=0.92)
    arr = dict(arrowstyle="->,head_width=0.25", color="#334155", lw=1.7)
    ax.annotate("", xy=(0.24, 0.67), xytext=(0.17, 0.67), arrowprops=arr)
    ax.text(0.205, 0.725, "Admit", ha="center", va="center", fontsize=8, fontweight="bold", color="#334155", bbox=lbl_bg)
    ax.annotate("", xy=(0.50, 0.67), xytext=(0.43, 0.67), arrowprops=arr)
    ax.text(0.465, 0.725, "POST /pay", ha="center", va="center", fontsize=7.8, fontweight="bold", color="#334155", bbox=lbl_bg)
    ax.annotate("", xy=(0.79, 0.78), xytext=(0.71, 0.70), arrowprops=dict(arrowstyle="->", color="#15803d", lw=1.9))
    ax.text(0.745, 0.78, "HMAC OK", ha="center", va="center", fontsize=8, fontweight="bold", color="#15803d", bbox=lbl_bg)
    ax.annotate("", xy=(0.79, 0.45), xytext=(0.71, 0.62), arrowprops=dict(arrowstyle="->", color="#dc2626", lw=1.9))
    ax.text(0.745, 0.51, "Decline", ha="center", va="center", fontsize=8, fontweight="bold", color="#dc2626", bbox=lbl_bg)
    ax.annotate("", xy=(0.52, 0.30), xytext=(0.35, 0.55), arrowprops=dict(arrowstyle="->", color="#ea580c", lw=1.7, ls="--"))
    ax.text(0.42, 0.43, "TTL=0", ha="center", va="center", fontsize=8, fontweight="bold", color="#ea580c", bbox=lbl_bg)
    ax.annotate("", xy=(0.60, 0.30), xytext=(0.60, 0.55), arrowprops=dict(arrowstyle="->", color="#ea580c", lw=1.7, ls="--"))
    ax.text(0.60, 0.43, "TTL=0", ha="center", va="center", fontsize=8, fontweight="bold", color="#ea580c", bbox=lbl_bg)
    ax.annotate("", xy=(0.14, 0.30), xytext=(0.10, 0.55), arrowprops=dict(arrowstyle="->", color="#475569", lw=1.6, ls=":"))
    ax.text(0.12, 0.43, "Sold==S", ha="center", va="center", fontsize=8, fontweight="bold", color="#475569", bbox=lbl_bg)

    fig.tight_layout(pad=0.2)
    fig.savefig(os.path.join(OUT_DIR, "fig_fsm_slide.png"))
    plt.close(fig)


if __name__ == "__main__":
    make_dual_queue_diagram()
    make_ntp_fairness_diagram()
    make_fsm_diagram()
    print("Generated slide diagrams in", OUT_DIR)
