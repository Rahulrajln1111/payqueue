#!/usr/bin/env python3
"""
Builds CS559_PayQueue_Presentation.pptx:
  - Widescreen 16:9 (13.333" x 7.5")
  - Beginner-friendly intuition callouts + rigorous technical deep-dives
  - Clickable interactive navigation pill-bar across slides (PowerPoint / Impress hyperlinks)
  - Embedded high-DPI architecture, FSM, NTP fairness, simulation, cluster, and FIO Lab 10 plots
  - Full presenter speaker notes on every slide
"""
import os
from pptx import Presentation
from pptx.util import Inches, Pt
from pptx.dml.color import RGBColor
from pptx.enum.shapes import MSO_SHAPE
from pptx.enum.text import PP_ALIGN, MSO_ANCHOR

ROOT = "/home/razz/Desktop/D/Sd/proj"
FIG_REP = os.path.join(ROOT, "report/figures")
FIG_SLIDE = os.path.join(ROOT, "presentation/assets")
OUT_PPTX = os.path.join(ROOT, "CS559_PayQueue_Presentation.pptx")

# Palette
NAVY = RGBColor(15, 23, 42)        # #0F172A
SLATE = RGBColor(51, 65, 85)       # #334155
MUTED = RGBColor(100, 116, 139)    # #64748B
BLUE = RGBColor(37, 99, 235)       # #2563EB
BLUE_BG = RGBColor(239, 246, 255)  # #EFF6FF
TEAL = RGBColor(13, 148, 136)      # #0D9488
GREEN = RGBColor(22, 163, 74)      # #16A34A
GREEN_BG = RGBColor(240, 253, 244) # #F0FDF4
AMBER = RGBColor(217, 119, 6)      # #D97706
AMBER_BG = RGBColor(255, 251, 235) # #FFFBEB
RED = RGBColor(220, 38, 38)        # #DC2626
RED_BG = RGBColor(254, 242, 242)   # #FEF2F2
INDIGO = RGBColor(79, 70, 229)     # #4F46E5
INDIGO_BG = RGBColor(238, 242, 255)# #EEF2FF
CARD_BG = RGBColor(248, 250, 252)  # #F8FAFC
BORDER = RGBColor(203, 213, 225)   # #CBD5E1
WHITE = RGBColor(255, 255, 255)


def set_bg(slide, color):
    bg = slide.background
    fill = bg.fill
    fill.solid()
    fill.fore_color.rgb = color


def add_rect(slide, x, y, w, h, fill_rgb, line_rgb=None, line_pt=1.0, rounded=True):
    shape_type = MSO_SHAPE.ROUNDED_RECTANGLE if rounded else MSO_SHAPE.RECTANGLE
    sh = slide.shapes.add_shape(shape_type, Inches(x), Inches(y), Inches(w), Inches(h))
    sh.fill.solid()
    sh.fill.fore_color.rgb = fill_rgb
    if line_rgb:
        sh.line.color.rgb = line_rgb
        sh.line.width = Pt(line_pt)
    else:
        sh.line.fill.background()
    if rounded and len(sh.adjustments) > 0:
        sh.adjustments[0] = 0.04
    return sh


def add_text(slide, x, y, w, h, text, size=14, bold=False, color=NAVY, align=PP_ALIGN.LEFT):
    tb = slide.shapes.add_textbox(Inches(x), Inches(y), Inches(w), Inches(h))
    tf = tb.text_frame
    tf.word_wrap = True
    tf.margin_left = Pt(4)
    tf.margin_right = Pt(4)
    tf.margin_top = Pt(2)
    tf.margin_bottom = Pt(2)
    p = tf.paragraphs[0]
    p.alignment = align
    run = p.add_run()
    run.text = text
    run.font.name = "DejaVu Sans"
    run.font.size = Pt(size)
    run.font.bold = bold
    run.font.color.rgb = color
    return tb


def add_card(slide, x, y, w, h, badge, title, bullets, bg=CARD_BG, border=BORDER, accent=BLUE, title_size=13.5, body_size=11.2):
    add_rect(slide, x, y, w, h, bg, border, line_pt=1.2, rounded=True)
    # Left accent bar
    add_rect(slide, x + 0.06, y + 0.12, 0.06, h - 0.24, accent, None, rounded=True)

    if badge:
        pill = add_rect(slide, x + 0.20, y + 0.12, min(w - 0.32, max(1.3, len(badge) * 0.088 + 0.25)), 0.26, accent, None, rounded=True)
        tfp = pill.text_frame
        tfp.vertical_anchor = MSO_ANCHOR.MIDDLE
        p0 = tfp.paragraphs[0]
        p0.alignment = PP_ALIGN.CENTER
        r0 = p0.add_run()
        r0.text = badge.upper()
        r0.font.name = "DejaVu Sans"
        r0.font.size = Pt(8.5)
        r0.font.bold = True
        r0.font.color.rgb = WHITE
        title_y = y + 0.43
    else:
        title_y = y + 0.12

    add_text(slide, x + 0.18, title_y, w - 0.28, 0.36, title, size=title_size, bold=True, color=NAVY)

    tb = slide.shapes.add_textbox(Inches(x + 0.18), Inches(title_y + 0.36), Inches(w - 0.28), Inches(h - (title_y - y) - 0.42))
    tf = tb.text_frame
    tf.word_wrap = True
    tf.margin_left = Pt(4)
    tf.margin_right = Pt(4)
    tf.margin_top = Pt(2)
    for idx, b in enumerate(bullets):
        p = tf.paragraphs[0] if idx == 0 else tf.add_paragraph()
        p.space_after = Pt(4.5)
        if isinstance(b, tuple):
            lead, rest = b
            r1 = p.add_run()
            r1.text = "• " + lead + " "
            r1.font.name = "DejaVu Sans"
            r1.font.size = Pt(body_size)
            r1.font.bold = True
            r1.font.color.rgb = NAVY
            r2 = p.add_run()
            r2.text = rest
            r2.font.name = "DejaVu Sans"
            r2.font.size = Pt(body_size)
            r2.font.color.rgb = SLATE
        else:
            r = p.add_run()
            r.text = "• " + b
            r.font.name = "DejaVu Sans"
            r.font.size = Pt(body_size)
            r.font.color.rgb = SLATE


def add_header_footer(slide, slide_num, total_slides, section_tag, title, subtitle=""):
    set_bg(slide, WHITE)
    # Top header band
    add_rect(slide, 0, 0, 13.333, 0.98, RGBColor(248, 250, 252), BORDER, line_pt=0.8, rounded=False)
    add_rect(slide, 0, 0, 0.10, 0.98, BLUE, None, rounded=False)
    add_text(slide, 0.26, 0.08, 9.0, 0.24, section_tag.upper(), size=9.5, bold=True, color=BLUE)
    add_text(slide, 0.26, 0.30, 10.2, 0.42, title, size=20, bold=True, color=NAVY)
    if subtitle:
        add_text(slide, 0.26, 0.68, 11.5, 0.26, subtitle, size=10.5, bold=False, color=MUTED)

    # Bottom footer bar
    add_rect(slide, 0, 7.12, 13.333, 0.38, NAVY, None, rounded=False)
    add_text(slide, 0.26, 7.17, 7.5, 0.25, "CS559 System Design · PayQueue (Om Anand 12341510 · Rahul Razz 12341690 · Roshan Raj 12341830)", size=8.8, color=RGBColor(203, 213, 225))
    add_text(slide, 11.8, 7.17, 1.3, 0.25, f"Slide {slide_num} / {total_slides}", size=9, bold=True, color=WHITE, align=PP_ALIGN.RIGHT)


def add_notes(slide, text):
    notes = slide.notes_slide.notes_text_frame
    notes.text = text


def add_kpi_strip(slide, y, items):
    n = len(items)
    gap = 0.18
    total_w = 12.73
    w = (total_w - gap * (n - 1)) / n
    for i, (num, label, col) in enumerate(items):
        x = 0.30 + i * (w + gap)
        add_rect(slide, x, y, w, 0.88, WHITE, col, line_pt=1.5, rounded=True)
        add_text(slide, x + 0.08, y + 0.08, w - 0.16, 0.44, num, size=19, bold=True, color=col, align=PP_ALIGN.CENTER)
        add_text(slide, x + 0.08, y + 0.50, w - 0.16, 0.32, label, size=9.2, bold=True, color=SLATE, align=PP_ALIGN.CENTER)


def build():
    prs = Presentation()
    prs.slide_width = Inches(13.333)
    prs.slide_height = Inches(7.5)
    blank = prs.slide_layouts[6]
    TOTAL = 14
    slides = []

    # =========================================================================
    # SLIDE 1: TITLE SLIDE
    # =========================================================================
    s1 = prs.slides.add_slide(blank)
    slides.append(s1)
    set_bg(s1, NAVY)
    add_rect(s1, 0, 0, 13.333, 0.14, BLUE, None, rounded=False)
    add_rect(s1, 0.65, 0.65, 3.6, 0.36, BLUE, None, rounded=True)
    add_text(s1, 0.72, 0.70, 3.45, 0.28, "CS559 SYSTEM DESIGN · SUB-THEME 2", size=10, bold=True, color=WHITE, align=PP_ALIGN.CENTER)

    add_text(s1, 0.65, 1.25, 12.0, 1.35, "PayQueue: Flash-Sale Bus Booking\nWithout Melting Checkout", size=34, bold=True, color=WHITE)
    add_text(s1, 0.65, 2.75, 11.6, 0.75, "A Distributed Two-Stage Payment-Queue Platform with Stratum-1 NTP Fair Admission,\nP2C Load Balancing, Stripe/Razorpay Orchestration, and FIO Storage Characterization", size=15, color=RGBColor(148, 163, 184))

    # Team cards
    team = [
        ("Om Anand", "Roll No: 12341510", "Architecture, Data Model & REST/SSE APIs"),
        ("Rahul Razz", "Roll No: 12341690", "Dual-Queue Engine, NTP Load Balancer & FSM"),
        ("Roshan Raj", "Roll No: 12341830", "Payment Convergence, Simulator & FIO Analysis"),
    ]
    for i, (name, roll, role) in enumerate(team):
        cx = 0.65 + i * 4.10
        add_rect(s1, cx, 3.85, 3.85, 1.35, RGBColor(30, 41, 59), RGBColor(71, 85, 105), line_pt=1.2, rounded=True)
        add_text(s1, cx + 0.18, 3.98, 3.5, 0.34, name, size=15, bold=True, color=WHITE)
        add_text(s1, cx + 0.18, 4.32, 3.5, 0.28, roll, size=11, bold=True, color=RGBColor(96, 165, 250))
        add_text(s1, cx + 0.18, 4.63, 3.5, 0.45, role, size=10, color=RGBColor(203, 213, 225))

    # Highlight metrics strip
    highlights = [
        ("4 Live VPS Nodes", "10.1.75.51 :3289 -> :3290-92"),
        ("0 Order Violations", "216 Cross-Node Races Fixed by NTP"),
        ("439.4 RPS · 0% Err", "200 Concurrent Clients via P2C LB"),
        ("31.7k FIO IOPS", "Lab 10 Storage Physics Verified"),
    ]
    for i, (big, sub) in enumerate(highlights):
        hx = 0.65 + i * 3.06
        add_rect(s1, hx, 5.55, 2.88, 1.05, RGBColor(15, 118, 110) if i % 2 == 1 else RGBColor(29, 78, 216), None, rounded=True)
        add_text(s1, hx + 0.1, 5.67, 2.68, 0.40, big, size=14.5, bold=True, color=WHITE, align=PP_ALIGN.CENTER)
        add_text(s1, hx + 0.1, 6.10, 2.68, 0.36, sub, size=9.2, color=RGBColor(226, 232, 240), align=PP_ALIGN.CENTER)

    add_text(s1, 0.65, 6.88, 12.0, 0.35, "Indian Institute of Technology Bhilai  |  Live App: http://10.1.75.51:3289  |  GitHub: github.com/Rahulrajln1111/payqueue  (Click any top tab on slides to jump!)", size=10, color=RGBColor(148, 163, 184))
    add_notes(s1, "Welcome! Today we present PayQueue, our CS559 System Design project solving flash-sale bus ticket booking across a live 4-VPS cluster with NTP-synchronized fairness, pluggable Stripe/Razorpay payments, and Lab 10 FIO storage analysis.")

    # =========================================================================
    # SLIDE 2: THE PROBLEM (BEGINNER ANALOGY + TECHNICAL REALITY)
    # =========================================================================
    s2 = prs.slides.add_slide(blank)
    slides.append(s2)
    add_header_footer(s2, 2, TOTAL, "1 · Motivation & Problem", "Why Flash Sales Crash Ordinary Booking Websites", "What happens when N = 50,000 riders click 'Pay Now' for S = 30 bus seats at the exact same second?")

    add_card(
        s2, 0.30, 1.18, 5.95, 5.65,
        "Beginner Intuition",
        "The Supermarket Cashier Analogy",
        [
            ("Imagine 30 concert tickets inside a store:", "At 10:00 AM, 50,000 shoppers rush through the doors at once."),
            ("Naive Design = No Velvet Rope:", "All 50,000 people crowd onto 30 checkout counters simultaneously."),
            ("What goes wrong immediately?", "Card machines freeze, two cashiers accidentally sell Seat 1A to two people, and shoppers whose phones hang keep seats hostage while real buyers get turned away!"),
            ("Our Solution = Two-Stage Velvet Rope:", "Only let 30 shoppers stand at the 30 payment counters! Everyone else waits comfortably in a numbered line outside. If Shopper #3's card declines, Shopper #31 steps up in < 1 second!"),
        ],
        bg=AMBER_BG, border=AMBER, accent=AMBER, title_size=15, body_size=11.8
    )

    add_card(
        s2, 6.48, 1.18, 6.55, 2.72,
        "Systems Failure Modes",
        "Three Technical Failures in Naive Architectures",
        [
            ("1. Overselling (Safety Violation):", "Check-then-act races allocate the same seat twice without row-level CAS."),
            ("2. Underselling (Liveness Violation):", "Abandoned carts lock inventory indefinitely without strict TTL sweepers."),
            ("3. Thundering-Herd Meltdown:", "O(N) concurrent gateway orders trigger PSP HTTP 429s & PostgreSQL WAL fdatasync lock convoys (capped at 188.5 sync commits/s on our VPS!)."),
        ],
        bg=RED_BG, border=RED, accent=RED, title_size=14, body_size=10.8
    )

    add_card(
        s2, 6.48, 4.08, 6.55, 2.75,
        "PayQueue Design Guarantee",
        "Our Three Non-Negotiable Objectives",
        [
            ("Zero Duplicate Allocations:", "Linearizable seat ownership enforced by PostgreSQL partial unique indexes."),
            ("Bounded Checkout Load (<= S - sold):", "External payment gateways NEVER see more than unsold seat count S."),
            ("True Arrival-Time Fairness:", "Multi-server requests stamped at Load Balancer edge via Stratum-1 NTP."),
        ],
        bg=GREEN_BG, border=GREEN, accent=GREEN, title_size=14, body_size=10.8
    )
    add_notes(s2, "Start with the beginner analogy on the left: 50,000 shoppers rushing 30 cashiers. Then pivot to the right: in systems terms, naive designs suffer overselling races, abandoned-cart underselling, and O(N) PSP + WAL fdatasync meltdowns.")

    # =========================================================================
    # SLIDE 3: TWO-STAGE PAYMENT QUEUE & INVARIANTS
    # =========================================================================
    s3 = prs.slides.add_slide(blank)
    slides.append(s3)
    add_header_footer(s3, 3, TOTAL, "2 · Core Mechanism", "The Two-Stage Payment Queue & Formal Invariants", "Separating unbounded demand intake (Waiting Queue) from capacity-gated checkout (Payment Queue)")

    s3.shapes.add_picture(os.path.join(FIG_SLIDE, "fig_dual_queue_slide.png"), Inches(0.28), Inches(1.15), width=Inches(8.15))

    add_card(
        s3, 8.58, 1.15, 4.45, 5.72,
        "Mathematical Invariants",
        "5 Provable System Invariants",
        [
            ("I1 · Capacity Bound:", "|PaymentQueue| + |Sold| <= S at every instant t."),
            ("I2 · Unique Ownership:", "Partial unique index on booking_seats(seat_id) WHERE released_at IS NULL."),
            ("I3 · Work Conservation:", "No seat stays idle while eligible riders wait in WaitingQueue."),
            ("I4 · Strict FIFO Promotion:", "promoted(u) => ts_NTP(u) < ts_NTP(v) for all waiting v."),
            ("I5 · Clean Sell-Out Purge:", "When |Sold| == S, trip -> COMPLETE & all waiters -> SOLD_OUT."),
        ],
        bg=INDIGO_BG, border=INDIGO, accent=INDIGO, title_size=13.5, body_size=10.6
    )

    add_rect(s3, 0.30, 4.92, 8.10, 1.95, BLUE_BG, BLUE, line_pt=1.2, rounded=True)
    add_text(s3, 0.48, 5.02, 7.8, 0.32, "Plain-English Walkthrough of a Flash Sale:", size=13, bold=True, color=BLUE)
    add_text(s3, 0.48, 5.38, 7.8, 1.40,
             "1. Riders join -> instantly parked in Redis Waiting Queue (zero seats locked yet; fast sub-ms ZADD).\n"
             "2. Admission Controller locks the trip row in PostgreSQL and admits exactly S riders -> each gets a 5-min HELD seat.\n"
             "3. Rider #3's UPI fails -> webhook frees Seat 1B -> Rider #(S+1) at HEAD of Waiting Queue is promoted in ~25 ms!\n"
             "4. Once Seat #S is paid -> Waiting Queue is purged automatically and remaining waiters get 'SOLD OUT'.",
             size=10.6, color=NAVY)
    add_notes(s3, "Walk through the two stages in the diagram: Stage 1 absorbs massive traffic in Redis without touching payment gateways; Stage 2 holds at most S-sold seats. Highlight the 5 invariants I1-I5 on the right.")

    # =========================================================================
    # SLIDE 4: DEPLOYED 4-VPS ARCHITECTURE
    # =========================================================================
    s4 = prs.slides.add_slide(blank)
    slides.append(s4)
    add_header_footer(s4, 4, TOTAL, "3 · Cluster Architecture", "Live 4-VPS Deployment Topology (stu23_sys1 – stu23_sys4)", "Every node runs inside a 1-vCPU, 512 MiB RAM Linux container with auto-healing 2-second watchdogs")

    s4.shapes.add_picture(os.path.join(FIG_REP, "fig_architecture.png"), Inches(0.28), Inches(1.15), width=Inches(8.25))

    add_card(
        s4, 8.68, 1.15, 4.35, 5.72,
        "4-VPS Node Map",
        "Port & Resource Layout",
        [
            ("sys1 (:2289 -> :3289):", "Custom Go L7 Load Balancer + RFC 5905 Stratum-1 NTP daemon."),
            ("sys2 (:2290 -> :3290):", "Stateless PayQueue Go 1.26 API + SSE Hub + Workers."),
            ("sys3 (:2291 -> :3291):", "Stateless PayQueue Go 1.26 API + SSE Hub + Workers."),
            ("sys4 (:2292 -> :3292):", "PayQueue Replica 3 + PostgreSQL 16.15 (:5432) + Redis 7.0.15 AOF (:6379) + Sandbox PSP (:4292)."),
            ("512 MiB Cgroup Tuning:", "GOMEMLIMIT=220MiB, GCPercent=200, DB_MAX_CONNS=12 (3x12=36 << 120 PG cap)."),
        ],
        bg=CARD_BG, border=SLATE, accent=BLUE, title_size=13.5, body_size=10.3
    )

    add_kpi_strip(s4, 5.55, [
        ("http://10.1.75.51:3289", "Single Public Client Entrypoint", BLUE),
        ("http://10.1.75.51:4292", "Hosted Sandbox PSP Frame", INDIGO),
        ("<= 2 Seconds", "Watchdog Crash Auto-Revival", GREEN),
    ])
    # Adjust kpi strip width so it doesn't overlap right card!
    # Wait: add_kpi_strip spans full 12.73" width! Let's replace with a left-aligned 8.25" banner instead!
    for _ in range(9):
        sp = s4.shapes[-1]
        sp._element.getparent().remove(sp._element)

    add_rect(s4, 0.28, 5.32, 8.25, 1.56, GREEN_BG, GREEN, line_pt=1.2, rounded=True)
    add_text(s4, 0.45, 5.40, 7.9, 0.30, "Why This Split Scales Cleanly Under Flash-Sale Load:", size=12.0, bold=True, color=GREEN)
    add_text(s4, 0.45, 5.72, 7.9, 1.08,
             "• Clients only ever talk to http://10.1.75.51:3289 (Load Balancer); static React 19 SPA + REST + SSE share one origin.\n"
             "• All 3 Go replicas are 100% stateless in memory — killing any backend mid-sale loses zero bookings or queue positions.\n"
             "• Browser checkout iframe talks to NAT-published Sandbox PSP (:4292), which posts HMAC webhooks back through :3289.",
             size=9.8, color=NAVY)
    add_notes(s4, "Show how our 4 university VPS containers map to the three architectural tiers. Highlight how we respected the 512 MiB cgroup memory ceiling using GOMEMLIMIT=220MiB and capped pgx connection pools.")

    # =========================================================================
    # SLIDE 5: NTP TIMESTAMPING & MULTI-SERVER FAIRNESS
    # =========================================================================
    s5 = prs.slides.add_slide(blank)
    slides.append(s5)
    add_header_footer(s5, 5, TOTAL, "3 · Clock Sync & Fairness", "Fair Queue Ordering via Load-Balancer RFC 5905 NTP", "Solving cross-backend race inversions so the user who clicked first ALWAYS gets served first")

    s5.shapes.add_picture(os.path.join(FIG_SLIDE, "fig_ntp_fairness_slide.png"), Inches(0.28), Inches(1.15), width=Inches(8.15))

    add_card(
        s5, 8.58, 1.15, 4.45, 5.72,
        "RFC 5905 Technical Deep-Dive",
        "How LB NTP Stamping Works",
        [
            ("Why In-Process SNTPv4?", "Docker containers lack CAP_SYS_TIME to mutate host kernel clocks; our LB tracks offset theta in userspace!"),
            ("Offset & Delay Math:", "theta = ((T2 - T1) + (T3 - T4)) / 2; picks lowest-RTT peer (time.google.com Stratum 1, ~5-8 ms offset)."),
            ("Strict >=1 us Monotonicity:", "Lock-free atomic CAS ensures t_next >= t_prev + 1000 ns (zero ties!)."),
            ("53-Bit Float64 Exactness:", "Redis ZSET uses IEEE-754 float64 (2^53 max int). Unix microseconds (~1.79x10^15 < 9.0x10^15) preserve 100% exact precision!"),
            ("Anti-Spoofing Security:", "LB strips any client-sent X-LB-* headers at ingress."),
        ],
        bg=BLUE_BG, border=BLUE, accent=BLUE, title_size=13.2, body_size=10.0
    )

    add_rect(s5, 0.28, 4.72, 8.15, 2.15, CARD_BG, BORDER, line_pt=1.2, rounded=True)
    add_text(s5, 0.45, 4.82, 7.8, 0.34, "End-to-End Header & Database Trace (Verified Live on /lb/ntp):", size=12.5, bold=True, color=NAVY)
    add_text(s5, 0.45, 5.20, 7.8, 1.55,
             "1. Ingress @ sys1 (:3289):  X-LB-Timestamp-Ns: 1796215923807396634  |  X-LB-NTP-Synced: true\n"
             "2. Redis Hot Queue:         ZADD NX pq:{trip}:waiting 1796215923807396 <user_id>  (exact microsecond score)\n"
             "3. PostgreSQL Durable Row:  INSERT INTO bookings (..., queue_token, lb_timestamp_ns, request_timestamp)\n"
             "4. Crash Rebuild Query:     ORDER BY CASE WHEN lb_timestamp_ns > 0 THEN lb_timestamp_ns ELSE queue_token END ASC",
             size=10.0, color=SLATE)
    add_notes(s5, "This slide is a favorite for viva questions! Explain first with the diagram why Redis INCR alone fails when Backend 2 is faster than Backend 4 (we measured 216 inversions in 48 concurrent joins!). Then explain the 53-bit IEEE-754 float64 trick: nanoseconds (10^18) round in float64, whereas microseconds (1.79x10^15 < 2^53) are 100% exact!")

    # =========================================================================
    # SLIDE 6: INSIDE THE CUSTOM GO L7 LOAD BALANCER
    # =========================================================================
    s6 = prs.slides.add_slide(blank)
    slides.append(s6)
    add_header_footer(s6, 6, TOTAL, "3 · Edge Load Balancing", "Inside the Custom Go Layer-7 Load Balancer", "Power-of-Two-Choices (P2C) dynamic scheduling, SSE streaming support, and instant circuit breaking")

    add_card(
        s6, 0.30, 1.18, 6.20, 2.75,
        "Beginner Intuition",
        "Why Plain Round-Robin Is Blind",
        [
            ("Asymmetric Servers:", "In our 4-VPS cluster, sys2 and sys3 run ONLY the API, whereas sys4 runs API + PostgreSQL + Redis + Sandbox PSP on 1 CPU core!"),
            ("Round-Robin's Mistake:", "Sends 33.3% of traffic to sys4 even when PostgreSQL is busy flushing WAL, slowing down every 3rd user."),
            ("Power-of-Two-Choices (P2C):", "Pick 2 healthy servers at random and send the user to whichever one has fewer active requests & faster recent response time!"),
        ],
        bg=AMBER_BG, border=AMBER, accent=AMBER, title_size=13.5, body_size=10.6
    )

    add_card(
        s6, 6.72, 1.18, 6.30, 2.75,
        "Scheduler Algorithm",
        "P2C + Epsilon-Greedy Score Formula",
        [
            ("Composite Load Score:", "LoadScore(b) = 2 * ActiveInFlight(b) + EWMA_Latency_ms(b) / 200."),
            ("EWMA Alpha = 0.2 (Clamped 5s):", "Adapts in ~10-20 requests; single outlier spike never poisons a node."),
            ("5% Epsilon-Greedy Exploration:", "1-in-20 requests probes a random healthy node so recovered backends rejoin rotation smoothly."),
        ],
        bg=BLUE_BG, border=BLUE, accent=BLUE, title_size=13.5, body_size=10.6
    )

    add_card(
        s6, 0.30, 4.12, 6.20, 2.75,
        "Streaming Engineering",
        "Real-Time SSE Without Poisoning Metrics",
        [
            ("Immediate Frame Flushing:", "ReverseProxy configured with FlushInterval = -1 so /api/v1/trips/{id}/stream pushes queue rank updates instantly."),
            ("Stream Metric Exclusion:", "SSE (Accept: text/event-stream) & WebSockets live for minutes — excluded from InFlight & EWMA so streaming nodes aren't penalized!"),
        ],
        bg=GREEN_BG, border=GREEN, accent=GREEN, title_size=13.5, body_size=10.6
    )

    add_card(
        s6, 6.72, 4.12, 6.30, 2.75,
        "High Availability",
        "Health Probes & Invisible Failover",
        [
            ("Deep Readiness Probes:", "Active 1s HTTP checks against /readyz verify BOTH Go server + PostgreSQL + Redis health."),
            ("Instant Passive Circuit Breaker:", "ECONNREFUSED / ECONNRESET trips Alive=false immediately (0s wait) and replays buffered idempotent bodies (/queue/join, /pay) to a live replica!"),
        ],
        bg=INDIGO_BG, border=INDIGO, accent=INDIGO, title_size=13.5, body_size=10.6
    )
    add_notes(s6, "Explain why P2C beats round-robin on our asymmetric cluster, why excluding SSE streams from EWMA latency is essential (otherwise a 2-minute EventSource stream looks like a 120,000ms slow HTTP call!), and how passive circuit breaking + body replay gives zero-502 failover.")

    # =========================================================================
    # SLIDE 7: BOOKING & SEAT STATE MACHINE + DUAL-STORE RECOVERY
    # =========================================================================
    s7 = prs.slides.add_slide(blank)
    slides.append(s7)
    add_header_footer(s7, 7, TOTAL, "4 · State Machine & Consistency", "Booking Finite-State Machine & Crash Recovery", "PostgreSQL owns ACID truth and seat locks; Redis provides O(log N) hot-path queue speed")

    s7.shapes.add_picture(os.path.join(FIG_SLIDE, "fig_fsm_slide.png"), Inches(0.28), Inches(1.15), width=Inches(8.25))

    add_card(
        s7, 8.68, 1.15, 4.35, 5.72,
        "ACID + Cache Synergy",
        "PostgreSQL vs. Redis Roles",
        [
            ("PostgreSQL 16 (Truth):", "trips (FOR UPDATE serialiser), seats (version CAS), booking_seats (live unique guard), queue_entries, outbox."),
            ("Redis 7 AOF (Coordination):", "pq:{trip}:waiting (ZSET), pq:{trip}:admitted (HASH), Pub/Sub channels, promote_lock."),
            ("What if Redis Crashes?", "ensureQueue detects missing/drifted keys and rebuilds ZSET & admitted slots from PostgreSQL automatically!"),
            ("Transactional Outbox:", "Events commit atomically with SQL state changes; outboxLoop drains with FOR UPDATE SKIP LOCKED."),
        ],
        bg=CARD_BG, border=SLATE, accent=TEAL, title_size=13.5, body_size=10.2
    )

    add_rect(s7, 0.28, 4.60, 8.25, 2.27, INDIGO_BG, INDIGO, line_pt=1.2, rounded=True)
    add_text(s7, 0.45, 4.70, 7.9, 0.34, "Smart Multi-Seat Handling (1–4 Seats per Booking):", size=12.5, bold=True, color=INDIGO)
    add_text(s7, 0.45, 5.08, 7.9, 1.65,
             "• Best-Available Seat Substitution: Riders can pick preferred seats (e.g., 1A, 1B); if taken while waiting, PromoteBooking automatically allocates best available seats in deck/row order so inventory never sits idle.\n"
             "• Head-of-Line Protection: If a group wants 3 seats, 5 seats are HELD in checkout, and only 2 are currently free, the group keeps its #1 head-of-line spot waiting for holds to resolve — unless total unsold < 3, in which case it marks SOLD_OUT so solo riders behind can advance!",
             size=10.2, color=NAVY)
    add_notes(s7, "Trace the booking lifecycle from QUEUED/WAITING through SEAT_HELD and PAYMENT_PENDING to CONFIRMED, FAILED, or EXPIRED. Emphasize that losing Redis cannot lose a ticket or double-allocate a seat.")

    # =========================================================================
    # SLIDE 8: PLUGGABLE PAYMENT ORCHESTRATION (MOCK, RAZORPAY, STRIPE)
    # =========================================================================
    s8 = prs.slides.add_slide(blank)
    slides.append(s8)
    add_header_footer(s8, 8, TOTAL, "4 · Payment Engineering", "Real Payment Integration: Sandbox PSP, Razorpay & Stripe", "One gateway-agnostic state machine with idempotency keys, HMAC webhooks, reconciler & late-capture refunds")

    add_card(
        s8, 0.30, 1.18, 4.05, 3.25,
        "Adapter 1 · Bundled",
        "Sandbox PSP (cmd/mockgw)",
        [
            ("Hosted on sys4 (:4292):", "Interactive UPI, Card (Luhn), Netbanking & Wallet modal."),
            ("Deterministic Scenarios:", "success, declined (fail@okhdfc / *0002), timeout (no webhook), & /late-capture trigger."),
            ("Signed Webhooks:", "X-Payqueue-Signature HMAC-SHA256 with exponential backoff retries."),
        ],
        bg=GREEN_BG, border=GREEN, accent=GREEN, title_size=13.2, body_size=10.2
    )

    add_card(
        s8, 4.55, 1.18, 4.10, 3.25,
        "Adapter 2 · India UPI/Cards",
        "Razorpay Production Adapter",
        [
            ("Orders & Refunds API:", "POST /v1/orders & /v1/payments/{id}/refund (amount in paise)."),
            ("Dual Verification:", "Browser checkout.js HMAC(order_id|payment_id) + authoritative X-Razorpay-Signature webhook."),
            ("Event Deduplication:", "X-Razorpay-Event-Id recorded in webhook_events primary key."),
        ],
        bg=BLUE_BG, border=BLUE, accent=BLUE, title_size=13.2, body_size=10.2
    )

    add_card(
        s8, 8.85, 1.18, 4.18, 3.25,
        "Adapter 3 · Global Cards",
        "Stripe Checkout Adapter",
        [
            ("Checkout Sessions:", "POST /v1/checkout/sessions with hold-bound Idempotency-Key header."),
            ("Replay-Safe Webhooks:", "Verifies Stripe-Signature (t=<ts>,v1=<hmac>) with +/-300s clock-skew guard."),
            ("NAT-Friendly Return:", "Server-side session verification on ?stripe_session_id= return + reconciler."),
        ],
        bg=INDIGO_BG, border=INDIGO, accent=INDIGO, title_size=13.2, body_size=10.2
    )

    add_card(
        s8, 0.30, 4.62, 12.73, 2.25,
        "Critical Edge-Case Safety",
        "How PayQueue Guarantees Money & Seats Always Converge",
        [
            ("1. Double-Click Pay Protection:", "Unique index payment_tx_booking_idx ensures retries reuse the exact persisted gateway_order_id."),
            ("2. Dropped Webhook Recovery:", "reconcileLoop polls Gateway.Status() every 45s for PENDING orders older than 90s."),
            ("3. Late Capture After Hold Expiry (Classic Ticketing Bug!):", "If a bank captures money AFTER the 5-min hold expired and the seat went to another rider, PayQueue NEVER double-assigns the seat — it records the payment and enqueues an automatic durable refund in the refunds table!"),
        ],
        bg=AMBER_BG, border=AMBER, accent=AMBER, title_size=13.5, body_size=10.5
    )
    add_notes(s8, "Highlight that PayQueue isn't just a toy queue: it implements the full payment.Gateway interface across Sandbox PSP, Razorpay, and Stripe, including the classic late-capture-after-expiry problem via automatic durable refunds.")

    # =========================================================================
    # SLIDE 9: REAL DISTRIBUTED SYSTEMS CHALLENGES SOLVED ON VPS
    # =========================================================================
    s9 = prs.slides.add_slide(blank)
    slides.append(s9)
    add_header_footer(s9, 9, TOTAL, "5 · Engineering Lessons", "Real Distributed Bugs Caught & Solved on Our 4-VPS Cluster", "Moving from single-node Docker to 4 resource-constrained VMs exposed real concurrency & tuning bugs")

    add_card(
        s9, 0.30, 1.20, 6.20, 5.65,
        "Bug #1 · Multi-Replica Race",
        "Concurrent Promotion Loop Conflict",
        [
            ("What Happened:", "When sys2, sys3, and sys4 all ran promotionLoop every 700ms simultaneously, two nodes peeked the same head waiter User_1 at the same millisecond."),
            ("The Subtle Failure:", "sys2 acquired lockTrip(), promoted User_1 to SEAT_HELD, and committed. 1ms later sys3 entered lockTrip(), saw User_1 was no longer WAITING, received ErrConflict — and the single-node error handler treated ErrConflict as 'ineligible', cancelling User_1's brand-new seat hold!"),
            ("Our Two-Layer Fix:", "(1) Added Redis single-writer lease (SET pq:{trip}:promote_lock NX PX 1500) per HLD spec; (2) Made ErrConflict re-verify latest.State.HoldsSeat() so sibling replicas become idempotent no-ops!"),
            ("Result:", "36/36 seats admitted & sold cleanly with 0 spurious cancellations."),
        ],
        bg=RED_BG, border=RED, accent=RED, title_size=14, body_size=10.6
    )

    add_card(
        s9, 6.80, 1.20, 6.23, 5.65,
        "Bug #2 & #3 · Cgroups & Connections",
        "PostgreSQL Pool Exhaustion & Watchdog Race",
        [
            ("SQLSTATE 53300 at C=50..200:", "Initial 200-client load ramp hit 5-10% HTTP 500s: 'remaining connection slots reserved for superuser'."),
            ("Root Cause:", "sys4 PostgreSQL had max_connections = 40 (37 non-superuser), while 3 Go replicas * 18 pgx conns = 54 > 37!"),
            ("Right-Sizing Fix:", "Raised PostgreSQL max_connections = 120 and bounded each replica to DB_MAX_CONNS = 12 (3 * 12 = 36 << 120), keeping total RAM well inside the 512 MiB cgroup limit -> 0.0% error rate at C=200!"),
            ("Rolling-Deploy Watchdog Lesson:", "Killing server BEFORE git fetch let the 2s watchdog respawn the old unlinked inode; ordering git reset --hard BEFORE pkill -x server made zero-downtime updates atomic."),
        ],
        bg=BLUE_BG, border=BLUE, accent=BLUE, title_size=14, body_size=10.6
    )
    add_notes(s9, "Professors love seeing real bugs discovered through testing! Share how multi-node testing exposed a sibling promotion race and a PostgreSQL connection-pool mismatch, and how both were systematically diagnosed and resolved.")

    # =========================================================================
    # SLIDE 10: EFFICIENCY & SURGE INVARIANCE ANALYSIS
    # =========================================================================
    s10 = prs.slides.add_slide(blank)
    slides.append(s10)
    add_header_footer(s10, 10, TOTAL, "5 · Efficiency Analysis", "Simulation Sweeps: Surge Invariance & The Hold-TTL Knee", "Discrete-event evaluation across S = 1,000 seats and N = 2,000 to 100,000 riders (log-normal payment times)")

    s10.shapes.add_picture(os.path.join(FIG_REP, "fig_sim_efficiency.png"), Inches(1.32), Inches(1.08), width=Inches(10.70))

    add_card(
        s10, 0.30, 5.08, 6.20, 1.82,
        "Key Finding 1 · Surge Invariance",
        "Completion Time Is Independent of N",
        [
            ("2k -> 100k Riders (50x Jump):", "Completion time stays identical at Tc = 531.77 s, Peak Checkouts = 1,000, Duplicates = 0!"),
            ("Why?", "Completion depends only on S and failure rounds log(0.5)/log(1-p), completely shielding the PSP from crowd size N."),
        ],
        bg=BLUE_BG, border=BLUE, accent=BLUE, title_size=12.5, body_size=9.8
    )

    add_card(
        s10, 6.80, 5.08, 6.23, 1.82,
        "Key Finding 2 · Hold-TTL Knee",
        "Why Both Too-Short and Too-Long TTLs Hurt",
        [
            ("Too Short (90s):", "Cuts off legitimate slow log-normal payers (median 60s) -> promotions jump to 767 & Tc worsens to 788.6 s!"),
            ("Optimal Knee (180s–300s):", "Minimizes both Tc (512.2–531.8 s) and wasted hold time (26.2k seat-s) before 600s cart-stranding creeps in."),
        ],
        bg=GREEN_BG, border=GREEN, accent=GREEN, title_size=12.5, body_size=9.8
    )
    add_notes(s10, "Point to Figure (a) on the left: increasing demand 50x from 2,000 to 100,000 riders changes completion time by 0.0 seconds and never lets concurrent checkouts exceed 1,000. Point to Figure (b) on the right: the U-shaped Hold-TTL trade-off proves why 180-300s is optimal.")

    # =========================================================================
    # SLIDE 11: DEDICATED FAIRNESS ANALYSIS & LIVE FLASH SALE
    # =========================================================================
    s11 = prs.slides.add_slide(blank)
    slides.append(s11)
    add_header_footer(s11, 11, TOTAL, "5 · Fairness Analysis", "Dedicated Fairness Analysis & 48-Rider Live Flash-Sale Proof", "Distinguishing Strict Arrival-Order Fairness (100%) from Bimodal Waiting-Time Jain's Index")

    add_kpi_strip(s11, 1.15, [
        ("36 / 36", "Seats Sold (100% Sell-Through)", GREEN),
        ("216 -> 0", "Cross-Node Inversions -> Violations", BLUE),
        ("8 / 8 (25.4 ms)", "Declined Checkouts Promoted", INDIGO),
        ("0 Duplicates", "4/4 Excess Waiters -> SOLD_OUT", TEAL),
    ])

    add_card(
        s11, 0.30, 2.22, 6.20, 4.65,
        "Fairness Dimension 1 & 2",
        "Order Fairness vs. Jain's Wait-Time Index",
        [
            ("1. Strict Arrival-Order Fairness = 100% (0 Violations):", "Out of C(48,2) = 1,128 rider pairs in our live burst across 3 backends, 216 pairs experienced Redis INCR inversion due to backend speed variance — ALL 216 were restored to true arrival order by X-LB-Timestamp-Ns!"),
            ("2. Why Overall Jain's Index J = 0.2116 (at p=0.80):", "By design, Cohort 1 (first S riders) waits w = 0 s (J_cohort1 = 1.0000!), while Cohort 2 (~419 promoted waiters) waits 60–240 s for Round-1 failures. That bimodal split lowers aggregate J."),
            ("3. Comparison Across Sub-Themes:", "Leaky Bucket (Sub-theme 3) raises J only by forcing artificial delays on early riders (leaving seats idle!). Payment Queue maximizes utilization (0 idle seats) with strict FIFO priority."),
        ],
        bg=INDIGO_BG, border=INDIGO, accent=INDIGO, title_size=13.5, body_size=10.2
    )

    add_card(
        s11, 6.80, 2.22, 6.23, 4.65,
        "Live Cluster Experiment (Trip 339fd8d2)",
        "Step-by-Step Telemetry on 10.1.75.51:3289",
        [
            ("Wave 1 · 48 Concurrent Riders Join:", "All 48 authenticated riders hit /queue/join in 1.29 s (P50 = 496 ms); 36 admitted to SEAT_HELD, 12 queued in WAITING."),
            ("Wave 2 · 8 Simulated Bank Declines:", "8 riders submit UPI fail@okhdfc on Sandbox PSP (:4292); signed failure webhooks release 8 seats."),
            ("Wave 3 · Instant FIFO Promotion:", "Top 8 waiters (ranked by LB Stratum-1 NTP timestamp) promoted to SEAT_HELD in 25.4 ms mean poll latency."),
            ("Wave 4 · Convergence & Purge:", "All 36 active holders pay successfully (1.10 s mean order->webhook->CONFIRMED); trip flips to COMPLETE & remaining 4 waiters purged as SOLD_OUT."),
        ],
        bg=GREEN_BG, border=GREEN, accent=GREEN, title_size=13.5, body_size=10.2
    )
    add_notes(s11, "Explain both fairness metrics clearly: arrival-order fairness is 100% (0 violations, 216 cross-node inversions fixed by NTP), while Jain's index over wait duration is ~0.21 because the first S riders get instant 0s admission while promoted waiters wait for failures—which is strictly Pareto-better than artificially delaying early riders!")

    # =========================================================================
    # SLIDE 12: LIVE 4-VPS CLUSTER PERFORMANCE
    # =========================================================================
    s12 = prs.slides.add_slide(blank)
    slides.append(s12)
    add_header_footer(s12, 12, TOTAL, "5 · Cluster Throughput", "Live 4-VPS HTTP Load Ramp & Dynamic P2C Scheduling", "Measured end-to-end through http://10.1.75.51:3289 across C = 10, 50, 100, and 200 concurrent clients")

    s12.shapes.add_picture(os.path.join(FIG_REP, "fig_live_cluster.png"), Inches(1.32), Inches(1.08), width=Inches(10.70))

    add_card(
        s12, 0.30, 5.08, 6.20, 1.82,
        "Throughput & Tail Latency",
        "406–439 RPS Peak with 0.0% Error Rate",
        [
            ("Low Concurrency (C=10):", "281.6 RPS, P50 = 13.9 ms, P95 = 88.2 ms, P99 = 93.8 ms, 0 errors."),
            ("High Surge (C=100 -> C=200):", "Sustains 404.2 -> 406.2 RPS (439.4 RPS peak run) with 0 errors across 1,600 requests."),
        ],
        bg=BLUE_BG, border=BLUE, accent=BLUE, title_size=12.5, body_size=9.8
    )

    add_card(
        s12, 6.80, 5.08, 6.23, 1.82,
        "Adaptive P2C Scheduling Proof",
        "Automatic CPU Protection for DB Node sys4",
        [
            ("Observed Traffic Split (Fig. b):", "At C=50–100, P2C automatically routed 79–85% of requests to pure API nodes sys2/sys3 and only 14.5–21% to DB-shared sys4!"),
            ("Why It Matters:", "Prevents API goroutines on sys4 from starving PostgreSQL & Redis CPU cycles."),
        ],
        bg=AMBER_BG, border=AMBER, accent=AMBER, title_size=12.5, body_size=9.8
    )
    add_notes(s12, "Show the live HTTP load test plots: zero errors all the way up to 200 concurrent clients, >400 RPS on 1-core cgroup containers, and look at panel (b): you can visibly see the orange bar (sys4) drop well below the dotted blind Round-Robin line because P2C detects sys4's shared DB load!")

    # =========================================================================
    # SLIDE 13: FIO STORAGE WORKLOAD ANALYSIS (CS559 LAB 10)
    # =========================================================================
    s13 = prs.slides.add_slide(blank)
    slides.append(s13)
    add_header_footer(s13, 13, TOTAL, "6 · CS559 Lab 10 Applied", "Storage I/O Physics with FIO on Database Node stu23_sys4", "Controlled fio-3.36 (ioengine=libaio, direct=1) experiments on /dev/vda4 ext4 backing PostgreSQL 16 & Redis 7")

    s13.shapes.add_picture(os.path.join(FIG_REP, "fig_fio_storage.png"), Inches(1.48), Inches(1.06), width=Inches(10.35))

    add_card(
        s13, 0.30, 5.05, 6.20, 1.88,
        "Lab 10 Workload Mapping & Trends",
        "What FIO Revealed About Our VPS Disk",
        [
            ("Random (A: 31.7k IOPS) vs Seq (D: 1,082.9 MiB/s):", "4K probes maximize IOPS; 256K scans maximize BW (= IOPS*BS) but hit 53.2 ms P99 at d=32 (8 MiB queued)."),
            ("Hypervisor virtio-blk Queueing:", "d=1 suffers a 2.11 ms virtualized exit penalty (460 IOPS); d=32 batches across virtqueues (69x IOPS!)."),
        ],
        bg=INDIGO_BG, border=INDIGO, accent=INDIGO, title_size=12.3, body_size=9.6
    )

    add_card(
        s13, 6.80, 5.05, 6.23, 1.88,
        "Architectural Payoff + Limitation",
        "Why Case E (WAL fdatasync) Proves Our Design",
        [
            ("188.5 Sync Commits/s Bound (4.6 ms avg, 12.1 ms P99):", "8K write-heavy CAS (Case C: 27.1 ms P99) + 16K WAL fdatasync prove un-gated 50k checkouts would stall on disk!"),
            ("Lab 10 Caveat:", "FIO generates synthetic block I/O (direct=1), not SQL plans, MVCC locks, or PG shared_buffers."),
        ],
        bg=RED_BG, border=RED, accent=RED, title_size=12.3, body_size=9.6
    )
    add_notes(s13, "Connect CS559 Lab 10 directly to PayQueue! Walk through Cases A, B, C, D across queue depths 1, 8, 32, and highlight Case E (16K sequential write with fdatasync=1): 188.5 sync commits/sec physically proves why gating checkouts in Redis before hitting PostgreSQL WAL is essential. Also state the Lab 10 caveat clearly: FIO approximates storage block patterns, not SQL execution.")

    # =========================================================================
    # SLIDE 14: LIVE DEMO WALKTHROUGH & REPOSITORIES
    # =========================================================================
    s14 = prs.slides.add_slide(blank)
    slides.append(s14)
    add_header_footer(s14, 14, TOTAL, "7 · Live Demo & Summary", "90-Second Live Demo Guide & Project Links", "Everything is live right now on http://10.1.75.51:3289 — try it from any browser on the campus network!")

    add_card(
        s14, 0.30, 1.18, 6.35, 5.68,
        "Live Demo Checklist",
        "Step-by-Step Interactive Walkthrough",
        [
            ("Step 1 · Inspect NTP & LB Health:", "Open http://10.1.75.51:3289/lb/status -> see Stratum-1/2 NTP sync offset, RTT, and live EWMA scores across :3290, :3291, :3292."),
            ("Step 2 · Rider Flash-Sale Checkout:", "Sign in as rider@payqueue.dev / Rider@12345 -> pick seats -> see live 'LB NTP Stamp' -> Pay with UPI rider@okhdfc -> instant PNR e-ticket!"),
            ("Step 3 · Admin Surge & Promotion:", "Sign in as admin@payqueue.dev / Admin@12345 -> run Demo Fill (35 riders on 30-seat bus: 30 HELD, 5 WAITING) -> decline one with fail@okhdfc -> watch Waiter #1 promote live via SSE!"),
            ("Step 4 · Late Capture Auto-Refund:", "Trigger late capture after TTL expiry -> observe automatic PROCESSED refund on the booking timeline."),
        ],
        bg=GREEN_BG, border=GREEN, accent=GREEN, title_size=14, body_size=10.5
    )

    add_card(
        s14, 6.90, 1.18, 6.13, 3.10,
        "Repositories & Artifacts",
        "Source Code, Benchmarks & Report",
        [
            ("PayQueue Full-Stack + FIO + Report:", "https://github.com/Rahulrajln1111/payqueue"),
            ("NTP + P2C Load Balancer (Go):", "https://github.com/Rahulrajln1111/load-balancer"),
            ("Live Cluster Entrypoint:", "http://10.1.75.51:3289  (PSP: http://10.1.75.51:4292)"),
            ("Interactive HTML5 Simulator Deck:", "presentation/interactive_deck.html"),
        ],
        bg=BLUE_BG, border=BLUE, accent=BLUE, title_size=13.5, body_size=10.3
    )

    add_card(
        s14, 6.90, 4.48, 6.13, 2.38,
        "Takeaway Summary",
        "Why PayQueue Succeeds Under Surge",
        [
            ("Safety:", "0 duplicate seat allocations across 100k-user simulations & live VPS bursts."),
            ("Fairness:", "Stratum-1 NTP ingress stamping corrected 216 cross-node races -> 0 violations."),
            ("Efficiency:", "Checkouts bounded <= S; 439 RPS on 512 MiB VMs; Stripe + Razorpay + PSP ready."),
        ],
        bg=NAVY, border=NAVY, accent=TEAL, title_size=13.5, body_size=10.2
    )
    # Fix text colors on dark card on s14!
    # Re-render dark summary card with light text cleanly:
    for _ in range(4):
        sp = s14.shapes[-1]
        sp._element.getparent().remove(sp._element)
    add_card(
        s14, 6.90, 4.48, 6.13, 2.38,
        "Takeaway Summary",
        "Why PayQueue Succeeds Under Surge",
        [
            ("Safety:", "0 duplicate seat allocations across 100k-user simulations & live VPS bursts."),
            ("Fairness:", "Stratum-1 NTP ingress stamping corrected 216 cross-node races -> 0 violations."),
            ("Efficiency:", "Checkouts bounded <= S; 439 RPS on 512 MiB VMs; Stripe + Razorpay + PSP ready."),
        ],
        bg=INDIGO_BG, border=INDIGO, accent=TEAL, title_size=13.5, body_size=10.2
    )
    add_notes(s14, "Wrap up with the 4-step live demo plan and open the floor for questions! Use the clickable section buttons at the top-right of any slide to jump directly to NTP math, FIO plots, or simulation curves during Q&A.")

    # =========================================================================
    # INTERACTIVE CLICKABLE SECTION JUMP BAR ON SLIDES 2..14
    # =========================================================================
    nav_targets = [
        ("Home", 0),
        ("Problem", 1),
        ("Dual-Q", 2),
        ("4-VPS", 3),
        ("NTP", 4),
        ("Payments", 7),
        ("Eval", 9),
        ("FIO", 12),
        ("Demo", 13),
    ]
    for s_idx in range(1, TOTAL):
        sl = slides[s_idx]
        start_x = 7.42
        btn_w = 0.61
        gap = 0.04
        for j, (lbl, target_idx) in enumerate(nav_targets):
            bx = start_x + j * (btn_w + gap)
            is_active = (s_idx == target_idx) or (target_idx == 4 and s_idx in (4, 5, 6)) or (target_idx == 9 and s_idx in (8, 9, 10, 11))
            fill_c = BLUE if is_active else WHITE
            txt_c = WHITE if is_active else SLATE
            b_sh = add_rect(sl, bx, 0.10, btn_w, 0.25, fill_c, BLUE if is_active else BORDER, line_pt=0.8, rounded=True)
            b_sh.click_action.target_slide = slides[target_idx]
            tf = b_sh.text_frame
            tf.vertical_anchor = MSO_ANCHOR.MIDDLE
            tf.margin_left = Pt(1)
            tf.margin_right = Pt(1)
            p = tf.paragraphs[0]
            p.alignment = PP_ALIGN.CENTER
            r = p.add_run()
            r.text = lbl
            r.font.name = "DejaVu Sans"
            r.font.size = Pt(7.2)
            r.font.bold = True
            r.font.color.rgb = txt_c

    prs.save(OUT_PPTX)
    print("Saved PowerPoint presentation:", OUT_PPTX)


if __name__ == "__main__":
    build()
