"""Walks random prices through the server's own per-position risk code, in its
continuous mode, and writes what it decided on every tick as JSON.

    python3 -I trailing.py /path/to/openalgo > trailing.json

Each step is "price stop best hit", with "-" for something that is not set.
"""
import json, random, sys
sys.dont_write_bytecode = True
sys.path.insert(0, sys.argv[1])
from services.risk.models import PositionRisk, Side, TrailMode
from services.risk.position import evaluate_position

rng = random.Random(20261224)
TICKS = [0.05, 0.01, 0.5, 1.0]

def number(x):
    return None if x is None else format(round(x, 6), "f").rstrip("0").rstrip(".")

cases = []
for i in range(150):
    tick = rng.choice(TICKS)
    places = 2
    snap = lambda v: round(round(v / tick) * tick, places)
    entry = snap(rng.uniform(5, 400))
    long_side = rng.random() < 0.5
    sign = 1 if long_side else -1
    stop_points = snap(rng.uniform(tick, entry * 0.4)) if rng.random() < 0.7 else 0
    target_points = snap(rng.uniform(tick, entry * 0.15)) if rng.random() < 0.6 else 0
    trail = snap(max(tick, rng.choice([tick, 0.3, 0.5, 1.0, 2.0, rng.uniform(0.05, entry * 0.3)]))) if rng.random() < 0.7 else 0
    stop = entry - sign * stop_points if stop_points else None
    target = entry + sign * target_points if target_points else None
    if target is not None and target <= 0:
        target = None
    # Where a stop or a target sits on a tick, floats must not decide a hit.
    stop = None if stop is None or stop <= 0 else round(stop, places)
    target = None if target is None else round(target, places)
    best = None
    price = entry
    steps = []
    start_stop = stop
    for _ in range(40):
        price = max(tick, snap(price + rng.choice([-1, 1]) * rng.uniform(0, entry * 0.03)))
        sent = rng.choice([price] * 12 + [0.0, -1.0])
        d = evaluate_position(PositionRisk(
            side=Side.BUY if long_side else Side.SELL, entry_price=entry, quantity=1,
            stop_price=stop, target_price=target, trailing_enabled=trail > 0,
            trail_step=trail, trail_trigger=min(1.0, trail), trail_mode=TrailMode.CONTINUOUS,
            highest_price=best if long_side else None, lowest_price=None if long_side else best), sent)
        best = d.highest_price if long_side else d.lowest_price
        best = None if best is None else round(best, places)
        stop = None if d.stop_price is None or d.stop_price <= 0 else round(d.stop_price, places)
        hit = d.reason.value if d.reason else None
        steps.append(" ".join(v or "-" for v in (number(sent), number(stop), number(best), hit)))
        if d.breached:
            break
    cases.append({"long": long_side, "entry": number(entry), "stop": number(start_stop),
                  "target": number(target), "trail": number(trail) if trail else None, "steps": steps})
json.dump(cases, sys.stdout, indent=None, separators=(",", ":"))
