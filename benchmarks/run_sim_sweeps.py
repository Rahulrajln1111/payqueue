#!/usr/bin/env python3
"""Runs the HLD Section 9.1 discrete-event simulation parameter sweeps locally."""
import json
import os
import subprocess

ROOT = "/home/razz/Desktop/D/Sd/proj"
SIM_BIN = os.path.join(ROOT, "backend/bin/simulate")
OUT_DIR = os.path.join(ROOT, "benchmarks/results")
os.makedirs(OUT_DIR, exist_ok=True)


def run_sim(seats=1000, users=50000, p=0.80, ttl=300, abandon=0.10, median=60, sigma=0.5, trials=3):
    cmd = [
        SIM_BIN,
        "-seats", str(seats),
        "-users", str(users),
        "-p", str(p),
        "-ttl", str(ttl),
        "-abandon", str(abandon),
        "-median", str(median),
        "-sigma", str(sigma),
        "-trials", str(trials),
        "-json",
    ]
    raw = subprocess.check_output(cmd, text=True)
    runs = json.loads(raw)
    n = len(runs)
    avg = {
        "seats": seats,
        "users": users,
        "demand_ratio": round(users / seats, 1),
        "p": p,
        "ttl": ttl,
        "abandon": abandon,
        "median_pay_s": median,
        "sold": runs[0]["sold"],
        "sell_through": round(sum(r["sell_through"] for r in runs) / n, 4),
        "completion_s": round(sum(r["completion_seconds"] for r in runs) / n, 2),
        "promotions": round(sum(r["promotions"] for r in runs) / n, 1),
        "duplicate_allocations": sum(r["duplicate_allocations"] for r in runs),
        "oversubscription_events": sum(r["oversubscription_events"] for r in runs),
        "peak_concurrent_checkouts": max(r["peak_concurrent_checkouts"] for r in runs),
        "wasted_hold_s": round(sum(r["wasted_hold_seconds"] for r in runs) / n, 1),
        "wait_p50_s": round(sum(r["wait_p50_seconds"] for r in runs) / n, 2),
        "wait_p95_s": round(sum(r["wait_p95_seconds"] for r in runs) / n, 2),
        "wait_p99_s": round(sum(r["wait_p99_seconds"] for r in runs) / n, 2),
        "jain_fairness": round(sum(r["jain_fairness_index"] for r in runs) / n, 4),
        "unserved_users": round(sum(r["unserved_users"] for r in runs) / n, 1),
        "expected_rounds": round(runs[0]["expected_rounds"], 2),
    }
    return avg


def main():
    sweeps = {
        "demand_ratio_sweep": [
            run_sim(seats=1000, users=u) for u in (2000, 10000, 50000, 100000)
        ],
        "success_prob_sweep": [
            run_sim(seats=1000, users=50000, p=prob) for prob in (0.50, 0.65, 0.80, 0.95)
        ],
        "hold_ttl_sweep": [
            run_sim(seats=1000, users=50000, p=0.80, ttl=t, median=60) for t in (90, 120, 180, 300, 600)
        ],
        "payment_time_sweep": [
            run_sim(seats=1000, users=50000, p=0.80, ttl=300, median=m) for m in (30, 60, 90, 150)
        ],
    }
    out_path = os.path.join(OUT_DIR, "simulation_sweeps.json")
    with open(out_path, "w") as f:
        json.dump(sweeps, f, indent=2)
    print(f"Wrote {out_path}")
    for k, rows in sweeps.items():
        print(f"\n=== {k} ===")
        for r in rows:
            print(r)


if __name__ == "__main__":
    main()
