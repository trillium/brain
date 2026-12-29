#!/usr/bin/env python3
"""Morning pass over the fleet self-reports: print only what is newly wrong.

    brain stores doctor --fleet --no-ssh --json | scripts/fleet-morning-pass.py --state FILE

Reads the doctor's JSON on stdin and compares it with the findings recorded in
FILE by the previous pass. A finding is one failing check on one machine, or one
machine that is silent. Prints a JSON object listing the findings that were not
in the previous pass (each with its fix line and evidence) and exits 0; prints
nothing when there are none, so a caller can stay quiet. FILE is then rewritten
with the current findings, so a finding that clears and comes back is new again.
An 'asleep' machine is not a finding: a closed laptop is back within a day.

Exit 2 with a message on stderr when the input is not a self-report view.
"""
import argparse
import json
import os
import sys


def findings(view):
    out = {}
    for r in view["self_reports"]:
        machine = r["machine"]
        if r["verdict"] == "silent":
            out[machine + "/silent"] = {
                "machine": machine, "check": "silent", "store": "",
                "message": r.get("detail", ""),
                "fix": "find why this Mac stopped reporting: is its sync poller and host-check job loaded, does its pinned bd run, is it online?",
                "evidence": {"heartbeat_at": r.get("heartbeat_at", ""), "reported_at": r.get("reported_at", ""), "build": r.get("build", "")},
            }
        for c in r.get("failing") or []:
            out["%s/%s/%s" % (machine, c["check"], c.get("store", ""))] = {
                "machine": machine, "check": c["check"], "store": c.get("store", ""),
                "message": c.get("message", ""), "fix": c.get("fix", ""),
                "evidence": {"first_failed_at": c.get("first_failed_at", ""), "last_checked_at": c.get("last_checked_at", ""), "build": c.get("build", "")},
            }
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--state", required=True, help="file holding the previous pass's finding keys")
    args = ap.parse_args()
    try:
        current = findings(json.load(sys.stdin))
    except (ValueError, KeyError, TypeError) as e:
        print("fleet-morning-pass: stdin is not 'brain stores doctor --fleet --no-ssh --json' output: %r" % (e,), file=sys.stderr)
        return 2
    try:
        with open(args.state) as f:
            previous = set(json.load(f))
    except FileNotFoundError:
        previous = set()
    new = [v for k, v in sorted(current.items()) if k not in previous]
    tmp = args.state + ".tmp"
    with open(tmp, "w") as f:
        json.dump(sorted(current), f)
    os.replace(tmp, args.state)
    if new:
        json.dump({"new": new}, sys.stdout, indent=2)
        print()
    return 0


if __name__ == "__main__":
    sys.exit(main())
