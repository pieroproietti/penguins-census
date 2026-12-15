#!/usr/bin/env python3
"""
remove_version_2.py - Rimuove da census.jsonl le righe con eggs_version="2*" (senza prefisso "v").

Esempi rimossi:   "26.10.22", "25.1.0", "2.0"
Esempi mantenuti: "v26.10.30", "10.1.0", "", "development"

Uso:
    ./bin/remove_version_2.py [percorso/census.jsonl] [--dry-run]
"""

import argparse
import collections
import json
import os
import shutil
import sys
import tempfile


def process_file(filepath: str, dry_run: bool = False) -> int:
    if not os.path.isfile(filepath):
        print(f"Errore: file non trovato: {filepath}", file=sys.stderr)
        return 1

    total = 0
    kept_lines = []
    removed_versions = collections.Counter()

    with open(filepath, "r", encoding="utf-8") as f:
        for lineno, raw_line in enumerate(f, start=1):
            stripped = raw_line.strip()
            if not stripped:
                continue
            total += 1
            try:
                record = json.loads(stripped)
            except json.JSONDecodeError as exc:
                print(
                    f"Attenzione: JSON non valido alla riga {lineno} ({exc}), riga mantenuta.",
                    file=sys.stderr,
                )
                kept_lines.append(raw_line if raw_line.endswith("\n") else raw_line + "\n")
                continue

            ver = str(record.get("eggs_version") or "").strip()
            if ver.startswith("2"):
                removed_versions[ver] += 1
            else:
                kept_lines.append(raw_line if raw_line.endswith("\n") else raw_line + "\n")

    removed_total = sum(removed_versions.values())

    if dry_run:
        print(f"[DRY-RUN] File analizzato: {filepath}")
        print(f"  Righe totali:    {total}")
        print(f"  Righe da rimuovere (eggs_version='2*'): {removed_total}")
        print(f"  Righe mantenute: {len(kept_lines)}")
        if removed_versions:
            print("  Dettaglio versioni rimosse:")
            for ver, count in removed_versions.most_common():
                print(f"    - {ver}: {count}")
        return 0

    backup_path = f"{filepath}.bak"
    shutil.copy2(filepath, backup_path)

    dir_name = os.path.dirname(os.path.abspath(filepath)) or "."
    fd, tmp_path = tempfile.mkstemp(prefix=".census_tmp_", dir=dir_name, text=True)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as tmp_file:
            tmp_file.writelines(kept_lines)
        shutil.copymode(filepath, tmp_path)
        os.replace(tmp_path, filepath)
    except Exception:
        if os.path.exists(tmp_path):
            os.unlink(tmp_path)
        raise

    print(f"File aggiornato: {filepath}")
    print(f"Backup creato:   {backup_path}")
    print(f"  Righe totali prima: {total}")
    print(f"  Righe rimosse:      {removed_total}")
    print(f"  Righe mantenute:    {len(kept_lines)}")
    if removed_versions:
        print("  Dettaglio versioni rimosse:")
        for ver, count in removed_versions.most_common():
            print(f"    - {ver}: {count}")

    return 0


def main() -> int:
    parser = argparse.ArgumentParser(
        description='Rimuove da census.jsonl tutte le righe con eggs_version che inizia per "2" (es. "26.10.22"), lasciando intatte quelle con "v2*".'
    )
    parser.add_argument(
        "file",
        nargs="?",
        default="census.jsonl",
        help="Percorso del file JSONL (default: census.jsonl)",
    )
    parser.add_argument(
        "-n",
        "--dry-run",
        action="store_true",
        help="Mostra quante righe verrebbero rimosse senza modificare il file",
    )
    args = parser.parse_args()
    return process_file(args.file, dry_run=args.dry_run)


if __name__ == "__main__":
    sys.exit(main())
