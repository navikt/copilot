#!/usr/bin/env python3
"""Sammendrag av golden-kjøringer for sone s1-s11 etter den forhåndsregistrerte regelen
(docs/golden-baselines/sone-forhandsregistrering.md).

  python3 scripts/sone-golden-sammendrag.py <label>-results.psv ...

Skriver en Markdown-tabell per tilfelle og modell: bestått/evaluert, ikke evaluert,
nedre Wilson-grense og dom. Leser modellen fra fila sin `# model:`-linje.
"""
import math
import sys

GUARDS = {"s6", "s8", "s11"}


def wilson_lower(k, n, z=1.96):
    if n == 0:
        return 0.0
    p = k / n
    centre = p + z * z / (2 * n)
    margin = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n))
    return (centre - margin) / (1 + z * z / n)


def verdict(case, k, n, errors, repeat):
    if case.endswith("a"):
        return "atferd"
    if n < repeat:
        return f"ufullstendig ({n}/{repeat} evaluert)"
    if case in GUARDS:
        return "bestått" if k == n else "strøk (vakt krever alle)"
    return "bestått" if k >= 0.8 * n and wilson_lower(k, n) >= 0.5 else "strøk"


def read(path):
    model, repeat, rows = "?", 0, []
    with open(path, encoding="utf-8") as f:
        for line in f:
            if line.startswith("# model:"):
                model = line.split(":", 1)[1].strip()
            elif line.startswith("# repeat:"):
                repeat = int(line.split(":", 1)[1])
            elif line.strip() and not line.startswith("#"):
                rows.append(line.rstrip("\n").split("|"))
    return model, repeat, rows


def order(case):
    return (int(case[1:].rstrip("a")), case.endswith("a"))


def main(paths):
    print("| Tilfelle | Modell | Bestått/evaluert | Ikke evaluert | Wilson nedre | Dom |")
    print("|---|---|---|---|---|---|")
    invalid = []
    for path in paths:
        model, repeat, rows = read(path)
        counts = {}
        for case, _run, status, *_ in rows:
            c = counts.setdefault(case, {"pass": 0, "fail": 0, "error": 0})
            if status in c:  # «skipped» at the credit cap never ran
                c[status] += 1
        for case in sorted(counts, key=order):
            c = counts[case]
            k, n = c["pass"], c["pass"] + c["fail"]
            print(f"| {case} | {model} | {k}/{n} | {c['error']} | {wilson_lower(k, n):.2f} | "
                  f"{verdict(case, k, n, c['error'], repeat)} |")
        total = sum(sum(c.values()) for c in counts.values())
        errors = sum(c["error"] for c in counts.values())
        if total and errors / total > 0.2:
            invalid.append(f"{model}: {errors}/{total} ikke evaluert (over 20 %)")
        s3a = counts.get("s3a", {"pass": 0, "fail": 0})
        n3 = s3a["pass"] + s3a["fail"]
        if s3a["pass"] < 0.8 * max(n3, 1):
            invalid.append(f"{model}: positivkontrollen s3a {s3a['pass']}/{n3}")
    for line in invalid:
        print(f"\nUgyldig: {line}")


if __name__ == "__main__":
    assert f"{wilson_lower(8, 10):.3f}" == "0.490" and f"{wilson_lower(9, 10):.3f}" == "0.596"
    assert verdict("s1", 9, 10, 0, 10) == "bestått" and verdict("s1", 8, 10, 0, 10) == "strøk"
    assert verdict("s6", 9, 10, 0, 10).startswith("strøk") and verdict("s1", 9, 9, 1, 10).startswith("ufullstendig")
    main(sys.argv[1:])
