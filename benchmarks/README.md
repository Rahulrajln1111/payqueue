# PayQueue Evaluation & CS559 Lab 10 FIO Benchmark Suite

This directory contains all reproducible evaluation harnesses, raw measurements, `.fio` storage workload definitions, and figure generators used in [`../report/report.pdf`](../report/report.pdf).

## Contents

```text
benchmarks/
├── README.md                     # Run instructions and environment details
├── run_sim_sweeps.py             # Discrete-event simulator sweeps (N/S, p, Hold TTL, payment time)
├── live_cluster_eval.py          # Multi-client HTTP load + 48-rider flash-sale & NTP fairness harness
├── generate_figures.py           # Matplotlib figure generator -> ../report/figures/*.png
├── results/
│   ├── simulation_sweeps.json    # Raw discrete-event sweep results (S=1,000, N up to 100,000)
│   └── live_cluster_eval.json    # Live 4-VPS cluster HTTP ramp & flash-sale measurements
└── fio/
    ├── jobs/                     # 13 controlled .fio job files (Cases A-D x iodepth {1,8,32} + Case E WAL)
    └── results/                  # Raw FIO JSON outputs + environment.txt + summary.json from stu23_sys4
```

## Chosen Database & FIO Workload Mapping (CS559 Lab 10)

* **Database:** PostgreSQL 16.15 (8 KiB heap/B-tree page size, WAL `fdatasync`) + Redis 7.0.15 (`appendonly yes`) on `stu23_sys4` (`172.17.0.93`, `/dev/vda4` ext4, Ubuntu 24.04.4 LTS, `fio-3.36`, `ioengine=libaio`, `direct=1`).
* **Case A (`randread`, `bs=4k`, 100% read, `iodepth` 1/8/32):** Point index probes (`bookings_active_user_trip_idx`, `seats_trip_status_idx`).
* **Case B (`randrw`, `bs=4k`, `rwmixread=70`, `iodepth` 1/8/32):** Mixed OLTP flash-sale reads + queue/booking inserts.
* **Case C (`randrw`, `bs=8k`, `rwmixread=30`, `iodepth` 1/8/32):** Write-heavy PostgreSQL 8 KiB seat CAS holds/confirmations and outbox updates.
* **Case D (`read`, `bs=256k`, 100% read, `iodepth` 1/8/32):** Sequential table scans / `QueueSnapshot` recovery / backups.
* **Case E (`write`, `bs=16k`, `fdatasync=1`, `iodepth=1`):** Synchronous PostgreSQL WAL + Redis AOF durability commit path.

## How to Run

```bash
# 1. Discrete-event simulation parameter sweeps
python3 benchmarks/run_sim_sweeps.py

# 2. Validate and run any FIO profile (ensure target path exists first)
mkdir -p ~/fio-lab && dd if=/dev/zero of=~/fio-lab/db-test.bin bs=1M count=256
fio --parse-only benchmarks/fio/jobs/caseA_randread_4k_d8.fio
fio benchmarks/fio/jobs/caseA_randread_4k_d8.fio --output=out.json --output-format=json

# 3. Live 4-VPS cluster HTTP load, NTP fairness & payment convergence test
LB_URL=http://10.1.75.51:3289 GW_URL=http://10.1.75.51:4292 python3 benchmarks/live_cluster_eval.py

# 4. Regenerate report plots and compile LaTeX PDF
python3 benchmarks/generate_figures.py
cd report && pdflatex report.tex && bibtex report && pdflatex report.tex && pdflatex report.tex
```
