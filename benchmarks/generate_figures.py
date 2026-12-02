#!/usr/bin/env python3
"""Generates publication-quality figures for the CS559 PayQueue Technical Report."""
import json
import os
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import matplotlib.patches as patches
import numpy as np

ROOT = "/home/razz/Desktop/D/Sd/proj"
FIG_DIR = os.path.join(ROOT, "report/figures")
os.makedirs(FIG_DIR, exist_ok=True)

plt.rcParams.update({
    "font.family": "DejaVu Sans",
    "font.size": 9,
    "axes.titlesize": 10,
    "axes.titleweight": "bold",
    "axes.labelsize": 9,
    "legend.fontsize": 8,
    "xtick.labelsize": 8,
    "ytick.labelsize": 8,
    "figure.dpi": 220,
})


def draw_box(ax, x, y, w, h, title, subtitle="", fc="#f8fafc", ec="#334155", title_color="#0f172a", lw=1.4):
    box = patches.FancyBboxPatch(
        (x, y), w, h,
        boxstyle="round,pad=0.012,rounding_size=0.018",
        facecolor=fc, edgecolor=ec, linewidth=lw,
    )
    ax.add_patch(box)
    if subtitle:
        ax.text(x + w / 2, y + h * 0.66, title, ha="center", va="center", fontsize=8.5, fontweight="bold", color=title_color)
        ax.text(x + w / 2, y + h * 0.30, subtitle, ha="center", va="center", fontsize=7.2, color="#334155")
    else:
        ax.text(x + w / 2, y + h / 2, title, ha="center", va="center", fontsize=8.5, fontweight="bold", color=title_color)


def make_architecture_figure():
    fig, ax = plt.subplots(figsize=(8.6, 4.2))
    ax.set_xlim(0, 1)
    ax.set_ylim(0, 1)
    ax.axis("off")

    # Tier backgrounds
    ax.add_patch(patches.FancyBboxPatch((0.02, 0.72), 0.96, 0.24, boxstyle="round,pad=0.01", facecolor="#eff6ff", edgecolor="#93c5fd", lw=1.0, ls="--"))
    ax.text(0.035, 0.93, "EDGE & NTP FAIRNESS TIER (stu23_sys1 · 10.1.75.51:3289)", fontsize=7.5, fontweight="bold", color="#1d4ed8")

    ax.add_patch(patches.FancyBboxPatch((0.02, 0.37), 0.96, 0.30, boxstyle="round,pad=0.01", facecolor="#f0fdf4", edgecolor="#86efac", lw=1.0, ls="--"))
    ax.text(0.035, 0.64, "STATELESS ADMISSION & BOOKING TIER (3x Go 1.26 Replicas · Checkouts <= S - sold)", fontsize=7.5, fontweight="bold", color="#15803d", bbox=dict(facecolor="#f0fdf4", edgecolor="none", pad=1.2))

    ax.add_patch(patches.FancyBboxPatch((0.02, 0.03), 0.96, 0.29, boxstyle="round,pad=0.01", facecolor="#fffbeb", edgecolor="#fcd34d", lw=1.0, ls="--"))
    ax.text(0.035, 0.29, "DATA, COORDINATION & PAYMENT TIER (stu23_sys4 + External Gateways)", fontsize=7.5, fontweight="bold", color="#b45309", bbox=dict(facecolor="#fffbeb", edgecolor="none", pad=1.2))

    # Nodes
    draw_box(ax, 0.04, 0.75, 0.20, 0.14, "Clients (SPA / REST / SSE)", "React 19 + EventSource", fc="#ffffff", ec="#64748b")
    draw_box(ax, 0.31, 0.75, 0.36, 0.14, "Go L7 Load Balancer (sys1 :3000 -> :3289)", "P2C + Epsilon-Greedy · Active /readyz Probes\nStamps X-LB-Timestamp-Ns (Monotonic)", fc="#dbeafe", ec="#2563eb")
    draw_box(ax, 0.74, 0.75, 0.22, 0.14, "RFC 5905 SNTPv4 Sync", "time.google.com / pool.ntp.org\nStratum 1-2 · >=1us spacing", fc="#e0e7ff", ec="#4f46e5")

    draw_box(ax, 0.05, 0.41, 0.26, 0.19, "Backend 1 (sys2 :3290)", "Go API + SSE Hub\nAdmission Lease + Workers", fc="#dcfce7", ec="#16a34a")
    draw_box(ax, 0.37, 0.41, 0.26, 0.19, "Backend 2 (sys3 :3291)", "Go API + SSE Hub\nAdmission Lease + Workers", fc="#dcfce7", ec="#16a34a")
    draw_box(ax, 0.69, 0.41, 0.26, 0.19, "Backend 3 (sys4 :3292)", "Go API + SSE Hub\nAdmission Lease + Workers", fc="#dcfce7", ec="#16a34a")

    draw_box(ax, 0.05, 0.06, 0.29, 0.19, "PostgreSQL 16.15 (sys4 :5432)", "ACID Source of Truth · FOR UPDATE\nbookings · seats (CAS) · outbox · refunds", fc="#fef3c7", ec="#d97706")
    draw_box(ax, 0.38, 0.06, 0.26, 0.19, "Redis 7.0.15 AOF (sys4 :6379)", "Waiting ZSET (score=LB NTP us)\nAdmitted HASH · Pub/Sub · Lease", fc="#fee2e2", ec="#dc2626")
    draw_box(ax, 0.68, 0.06, 0.27, 0.19, "Pluggable Payment Gateways", "Sandbox PSP (:4292) · Razorpay · Stripe\nHMAC Webhooks + Reconciler", fc="#f3e8ff", ec="#9333ea")

    arrow = dict(arrowstyle="->", color="#334155", lw=1.2)
    ax.annotate("", xy=(0.31, 0.82), xytext=(0.24, 0.82), arrowprops=arrow)
    ax.annotate("", xy=(0.67, 0.82), xytext=(0.74, 0.82), arrowprops=dict(arrowstyle="<->", color="#4f46e5", lw=1.2))

    for bx in (0.18, 0.50, 0.82):
        ax.annotate("", xy=(bx, 0.60), xytext=(0.49, 0.75), arrowprops=arrow)
    ax.annotate("", xy=(0.20, 0.25), xytext=(0.18, 0.41), arrowprops=dict(arrowstyle="->", color="#64748b", lw=1.0))
    ax.annotate("", xy=(0.51, 0.25), xytext=(0.50, 0.41), arrowprops=dict(arrowstyle="<->", color="#64748b", lw=1.0))
    ax.annotate("", xy=(0.81, 0.25), xytext=(0.82, 0.41), arrowprops=dict(arrowstyle="<->", color="#7e22ce", lw=1.0))

    fig.tight_layout(pad=0.3)
    fig.savefig(os.path.join(FIG_DIR, "fig_architecture.png"))
    plt.close(fig)


def make_sim_figure():
    with open(os.path.join(ROOT, "benchmarks/results/simulation_sweeps.json")) as f:
        sweeps = json.load(f)

    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(8.6, 3.1))

    # Left: Demand Surge Invariance + Success Prob
    d_rows = sweeps["demand_ratio_sweep"]
    ratios = [f"{int(r['demand_ratio'])}x\n({r['users']//1000}k)" for r in d_rows]
    tc = [r["completion_s"] for r in d_rows]
    p95 = [r["wait_p95_s"] for r in d_rows]
    peak = [r["peak_concurrent_checkouts"] for r in d_rows]

    x = np.arange(len(ratios))
    w = 0.26
    ax1.bar(x - w, tc, width=w, label="Completion $T_c$ (s)", color="#2563eb")
    ax1.bar(x, p95, width=w, label="Admitted Wait $P_{95}$ (s)", color="#0d9488")
    ax1.bar(x + w, peak, width=w, label="Peak Checkouts ($\\leq S$)", color="#f59e0b")
    ax1.set_xticks(x)
    ax1.set_xticklabels(ratios)
    ax1.set_xlabel("Demand Surge Ratio $N/S$ ($S=1,000$ seats)")
    ax1.set_ylabel("Seconds / Concurrent Slots")
    ax1.set_title("(a) Surge Invariance ($N = 2\\text{k} \\to 100\\text{k}$, 0 Oversells)")
    ax1.grid(axis="y", alpha=0.3)
    ax1.legend(loc="upper right", framealpha=0.9)

    # Right: Hold TTL Knee Curve
    t_rows = sweeps["hold_ttl_sweep"]
    ttls = [r["ttl"] for r in t_rows]
    t_comp = [r["completion_s"] for r in t_rows]
    wasted_k = [r["wasted_hold_s"] / 1000.0 for r in t_rows]

    color1 = "#dc2626"
    color2 = "#4f46e5"
    l1 = ax2.plot(ttls, t_comp, marker="o", lw=2.0, color=color1, label="Completion Time $T_c$ (s)")
    ax2.set_xlabel("Seat Hold TTL (seconds)")
    ax2.set_ylabel("Completion Time $T_c$ (s)", color=color1)
    ax2.tick_params(axis="y", labelcolor=color1)
    ax2.axvspan(180, 300, color="#dcfce7", alpha=0.55, label="Optimal Knee (180-300s)")
    ax2.grid(True, alpha=0.3)

    ax2b = ax2.twinx()
    l2 = ax2b.plot(ttls, wasted_k, marker="s", lw=1.8, ls="--", color=color2, label="Wasted Hold ($10^3$ seat-s)")
    ax2b.set_ylabel("Wasted Hold ($\\times 10^3$ seat-s)", color=color2)
    ax2b.tick_params(axis="y", labelcolor=color2)

    lines = l1 + l2
    labels = [l.get_label() for l in lines]
    ax2.legend(lines, labels, loc="upper right", framealpha=0.9)
    ax2.set_title("(b) Hold-TTL Trade-Off Curve ($p=0.80$, Med Pay $60$s)")

    fig.tight_layout()
    fig.savefig(os.path.join(FIG_DIR, "fig_sim_efficiency.png"))
    plt.close(fig)


def make_live_cluster_figure():
    with open(os.path.join(ROOT, "benchmarks/results/live_cluster_eval.json")) as f:
        live = json.load(f)

    ramp = live["concurrency_ramp"]
    concs = [str(r["concurrency"]) for r in ramp]
    rps = [r["rps"] for r in ramp]
    p50 = [r["lat_p50_ms"] for r in ramp]
    p95 = [r["lat_p95_ms"] for r in ramp]
    p99 = [r["lat_p99_ms"] for r in ramp]

    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(8.6, 3.1))

    x = np.arange(len(concs))
    ax1.bar(x, rps, width=0.45, color="#0ea5e9", alpha=0.85, label="Throughput (RPS)")
    ax1.set_xticks(x)
    ax1.set_xticklabels([f"C={c}" for c in concs])
    ax1.set_xlabel("Concurrent HTTP Clients (0% Error Rate)")
    ax1.set_ylabel("Throughput (req/s)", color="#0369a1")
    ax1.grid(axis="y", alpha=0.3)

    ax1b = ax1.twinx()
    ax1b.plot(x, p50, marker="o", lw=1.8, color="#16a34a", label="$P_{50}$ (ms)")
    ax1b.plot(x, p95, marker="^", lw=1.8, color="#ea580c", label="$P_{95}$ (ms)")
    ax1b.plot(x, p99, marker="d", lw=1.6, ls="--", color="#dc2626", label="$P_{99}$ (ms)")
    ax1b.set_ylabel("End-to-End HTTP Latency (ms)")

    h1, lab1 = ax1.get_legend_handles_labels()
    h2, lab2 = ax1b.get_legend_handles_labels()
    ax1.legend(h1 + h2, lab1 + lab2, loc="upper left", fontsize=7.2, framealpha=0.9)
    ax1.set_title("(a) 4-VPS Cluster Throughput & Latency via LB")

    # Right: P2C Load Distribution across sys2 (:3290), sys3 (:3291), sys4 (:3292 + DB)
    s2 = [r["backend_distribution"].get("10.1.75.51:3290", 0) for r in ramp]
    s3 = [r["backend_distribution"].get("10.1.75.51:3291", 0) for r in ramp]
    s4 = [r["backend_distribution"].get("10.1.75.51:3292", 0) for r in ramp]

    w = 0.25
    ax2.bar(x - w, s2, width=w, label="sys2 (:3290 API)", color="#2563eb")
    ax2.bar(x, s3, width=w, label="sys3 (:3291 API)", color="#0d9488")
    ax2.bar(x + w, s4, width=w, label="sys4 (:3292 API + DB/Redis)", color="#f59e0b")
    ax2.axhline(400 / 3.0, color="#64748b", ls=":", lw=1.1, label="Blind Round-Robin (133)")
    ax2.set_xticks(x)
    ax2.set_xticklabels([f"C={c}" for c in concs])
    ax2.set_xlabel("Concurrency Level (400 reqs/stage)")
    ax2.set_ylabel("Requests Routed by P2C Scheduler")
    ax2.set_title("(b) P2C Shedding from DB-Shared sys4")
    ax2.grid(axis="y", alpha=0.3)
    ax2.legend(loc="upper right", fontsize=7.2, framealpha=0.9)

    fig.tight_layout()
    fig.savefig(os.path.join(FIG_DIR, "fig_live_cluster.png"))
    plt.close(fig)


def make_fio_figure():
    with open(os.path.join(ROOT, "benchmarks/fio/results/summary.json")) as f:
        rows = json.load(f)
    by_id = {r["job_id"]: r for r in rows}

    cases = [
        ("caseA_randread_4k", "A: 4K RandRead\n(Index Probe)"),
        ("caseB_randrw_4k_70r", "B: 4K 70/30 RW\n(OLTP Mix)"),
        ("caseC_randrw_8k_30r", "C: 8K 30/70 RW\n(PG Heap/CAS)"),
        ("caseD_seqread_256k", "D: 256K SeqRead\n(Table Scan)"),
    ]
    depths = [1, 8, 32]
    colors = {1: "#94a3b8", 8: "#0ea5e9", 32: "#1d4ed8"}

    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(8.6, 3.2))
    x = np.arange(len(cases))
    w = 0.25

    for idx, d in enumerate(depths):
        iops_vals = [by_id[f"{cid}_d{d}"]["total_iops"] for cid, _ in cases]
        ax1.bar(x + (idx - 1) * w, iops_vals, width=w, color=colors[d], label=f"iodepth={d}")

    ax1.set_yscale("log")
    ax1.set_xticks(x)
    ax1.set_xticklabels([lbl for _, lbl in cases], fontsize=7.5)
    ax1.set_ylabel("Total IOPS (log scale)")
    ax1.set_title("(a) FIO IOPS Scaling by Workload & Queue Depth")
    ax1.grid(axis="y", which="both", alpha=0.3)
    ax1.legend(loc="upper right", framealpha=0.9)

    # Right: P99 tail latency (ms) across Cases A-D + Case E WAL fsync reference line
    for idx, d in enumerate(depths):
        p99_ms = [by_id[f"{cid}_d{d}"]["clat_p99_us"] / 1000.0 for cid, _ in cases]
        ax2.bar(x + (idx - 1) * w, p99_ms, width=w, color=colors[d], label=f"iodepth={d}")

    wal_p99_ms = by_id["caseE_wal_seqwrite_16k_fsync"]["clat_p99_us"] / 1000.0
    wal_avg_ms = by_id["caseE_wal_seqwrite_16k_fsync"]["clat_avg_us"] / 1000.0
    ax2.axhline(wal_p99_ms, color="#dc2626", ls="--", lw=1.3, label=f"WAL 16K fdatasync $P_{{99}}$ ({wal_p99_ms:.1f} ms)")
    ax2.axhline(wal_avg_ms, color="#16a34a", ls=":", lw=1.3, label=f"WAL 16K fdatasync Avg ({wal_avg_ms:.1f} ms)")
    ax2.set_xticks(x)
    ax2.set_xticklabels([lbl for _, lbl in cases], fontsize=7.5)
    ax2.set_ylabel("Completion Tail Latency $P_{99}$ (ms)")
    ax2.set_title("(b) Tail Latency ($P_{99}$) & WAL Commit Bound")
    ax2.grid(axis="y", alpha=0.3)
    ax2.legend(loc="upper left", fontsize=7.1, framealpha=0.9)

    fig.tight_layout()
    fig.savefig(os.path.join(FIG_DIR, "fig_fio_storage.png"))
    plt.close(fig)


if __name__ == "__main__":
    make_architecture_figure()
    make_sim_figure()
    make_live_cluster_figure()
    make_fio_figure()
    print("Generated all 4 report figures in", FIG_DIR)
