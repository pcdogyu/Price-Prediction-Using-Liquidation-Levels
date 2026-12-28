#!/usr/bin/env python3
"""Online logical migration of the standalone market store. See README for cutover."""
import argparse
import os
import secrets
import shutil
import sqlite3
import zlib
from pathlib import Path

TABLES = ("market_migrations", "market_legacy_id_map", "book_snapshots",
          "wall_events", "liquidations", "market_metrics", "candles")
DICT = (Path(__file__).resolve().parents[1] / "internal/store/metric_dictionary.txt").read_bytes().strip()
LOG = "market_move_changes"
CHUNK = 25000


def pack(raw):
    if isinstance(raw, str):
        raw = raw.encode()
    if raw.startswith(b"\x01") or len(raw) > 1 << 20:
        return raw
    compressor = zlib.compressobj(3, zlib.DEFLATED, 15, 4, zdict=DICT)
    encoded = b"\x01" + compressor.compress(raw) + compressor.flush()
    return encoded if len(encoded) < len(raw) else raw


def unpack(raw):
    if not raw.startswith(b"\x01"):
        return raw
    reader = zlib.decompressobj(zdict=DICT)
    value = reader.decompress(raw[1:], (1 << 20) + 1)
    if not reader.eof or reader.unused_data or len(value) > 1 << 20:
        raise ValueError("bad metric frame")
    return value


def connect(path, create=False):
    mode = "rwc" if create else "rw"
    db = sqlite3.connect(path.as_uri() + "?mode=" + mode, uri=True, timeout=15)
    db.execute("PRAGMA busy_timeout=15000")
    return db


def install_log(db):
    names = {r[0] for r in db.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")}
    if names != set(TABLES) or db.execute("SELECT 1 FROM sqlite_master WHERE type IN ('view','trigger')").fetchone():
        raise RuntimeError("unexpected schema or already migrated")
    if not db.execute("SELECT 1 FROM market_migrations").fetchone():
        raise RuntimeError("missing standalone market migration marker")
    with db:
        db.execute("BEGIN IMMEDIATE")
        db.execute(f"CREATE TABLE {LOG}(seq INTEGER PRIMARY KEY, tbl TEXT NOT NULL, rid INTEGER NOT NULL)")
        for table in TABLES:
            for event, refs in (("INSERT", ["NEW"]), ("UPDATE", ["OLD", "NEW"]), ("DELETE", ["OLD"])):
                statements = "".join(f"INSERT INTO {LOG}(tbl,rid) VALUES('{table}',{ref}.rowid);" for ref in refs)
                db.execute(f"CREATE TRIGGER move_{table}_{event} AFTER {event} ON {table} BEGIN {statements} END")


def remove_log(db):
    with db:
        db.execute("BEGIN IMMEDIATE")
        for table in TABLES:
            for event in ("INSERT", "UPDATE", "DELETE"):
                db.execute(f"DROP TRIGGER IF EXISTS move_{table}_{event}")
        db.execute(f"DROP TABLE IF EXISTS {LOG}")


def target(path, source, create):
    db = connect(path, create)
    db.execute("PRAGMA cache_size=-196608")
    db.execute("PRAGMA temp_store=FILE")
    db.execute("PRAGMA synchronous=NORMAL")
    db.execute("ATTACH DATABASE ? AS src", (source.as_uri() + "?mode=ro",))
    db.execute("PRAGMA src.cache_size=-8192")
    db.execute("CREATE TEMP TABLE changed(rid INTEGER PRIMARY KEY)")
    db.create_function("pack", 1, pack)
    db.create_function("unpack", 1, unpack)
    return db


def transfer(db, table, bounds=None, changed=None):
    # The INSERT and the byte/value comparison see one consistent source snapshot.
    cols = [row[1] for row in db.execute(f"PRAGMA src.table_info({table})")]
    if not cols or not all(c.isidentifier() for c in cols):
        raise RuntimeError("invalid columns")
    selects, checks = [], []
    for c in cols:
        if table == "market_metrics" and c == "payload":
            selects.append("pack(a.payload)")
            checks.append("unpack(b.payload) IS NOT unpack(CAST(a.payload AS BLOB))")
        else:
            selects.append("a." + c)
            checks.append(f"b.{c} IS NOT a.{c}")
    args = bounds or ()
    where = "a.rowid BETWEEN ? AND ?" if bounds else "a.rowid IN (SELECT rid FROM changed)"
    with db:
        db.execute("BEGIN")
        if changed is not None:
            db.execute("DELETE FROM changed")
            db.executemany("INSERT INTO changed VALUES(?)", ((rid,) for rid in changed))
            db.execute(f"DELETE FROM main.{table} WHERE rowid IN (SELECT rid FROM changed)")
        verb = "INSERT" if bounds else "INSERT OR REPLACE"
        count = db.execute(f"{verb} INTO main.{table}(rowid,{','.join(cols)}) "
                           f"SELECT a.rowid,{','.join(selects)} FROM src.{table} a WHERE {where}", args).rowcount
        mismatch = db.execute(f"SELECT 1 FROM src.{table} a LEFT JOIN main.{table} b ON b.rowid=a.rowid "
                              f"WHERE {where} AND (b.rowid IS NULL OR {' OR '.join(checks)}) LIMIT 1", args).fetchone()
        if mismatch:
            raise RuntimeError(f"verification failed: {table}")
    return count


def build(source, work, generation):
    for filename, tables, marker in [
        ("liquidations.db", ("liquidations",), "liquidation_generation"),
        ("market.db", tuple(t for t in TABLES if t != "liquidations"), "market_liquidation_split"),
    ]:
        db = target(work / filename, source, True)
        try:
            for table in tables:
                ddl = db.execute("SELECT sql FROM src.sqlite_master WHERE type='table' AND name=?", (table,)).fetchone()[0]
                db.execute(ddl)
                low = db.execute(f"SELECT rowid FROM src.{table} ORDER BY rowid LIMIT 1").fetchone()
                high = db.execute(f"SELECT rowid FROM src.{table} ORDER BY rowid DESC LIMIT 1").fetchone()
                total = 0
                if low and high:
                    for start in range(low[0], high[0] + 1, CHUNK):
                        total += transfer(db, table, (start, min(high[0], start + CHUNK - 1)))
                        if total and total % 500000 < CHUNK:
                            print("verified", table, total, flush=True)
                print("rows verified", table, total, flush=True)
                indexes = db.execute("SELECT name,sql FROM src.sqlite_master WHERE type='index' AND tbl_name=? AND sql IS NOT NULL", (table,)).fetchall()
                for name, ddl in indexes:
                    if name == "liquidation_time_page":
                        ddl = "CREATE INDEX liquidation_time_page ON liquidations(exchange,event_ts,id)"
                    if name == "liquidation_symbol_page":
                        ddl = "CREATE INDEX liquidation_symbol_page ON liquidations(exchange,symbol,event_ts,id)"
                    print("index", name, flush=True)
                    db.execute(ddl)
            with db:
                db.execute(f"CREATE TABLE {marker}(generation TEXT PRIMARY KEY)")
                db.execute(f"INSERT INTO {marker} VALUES(?)", (generation,))
            db.execute("PRAGMA analysis_limit=1000")
            db.execute("ANALYZE main")
            if db.execute("PRAGMA main.quick_check").fetchall() != [("ok",)]:
                raise RuntimeError(f"quick_check failed: {filename}")
            print("checked", filename, flush=True)
        finally:
            db.close()

def replay(db, source, work, generation, final):
    market = target(work / "market.db", source, False)
    events = target(work / "liquidations.db", source, False)
    try:
        for dest, name in ((market, "market_liquidation_split"), (events, "liquidation_generation")):
            if dest.execute(f"SELECT generation FROM {name}").fetchall() != [(generation,)]:
                raise RuntimeError("wrong database generation")
        triggers = db.execute("SELECT count(*) FROM sqlite_master WHERE type='trigger' AND name LIKE 'move_%'").fetchone()[0]
        if triggers != len(TABLES) * 3:
            raise RuntimeError("change capture incomplete")
        while True:
            changes = db.execute(f"SELECT seq,tbl,rid FROM {LOG} ORDER BY seq LIMIT 10000").fetchall()
            if not changes:
                break
            for table in TABLES:
                rows = {rid for _, name, rid in changes if name == table}
                if rows:
                    dest = events if table == "liquidations" else market
                    transfer(dest, table, changed=rows)
            # A crash before acknowledgement replays these rowids idempotently.
            with db:
                db.execute(f"DELETE FROM {LOG} WHERE seq<=?", (changes[-1][0],))
            print("changes verified", len(changes), flush=True)
            if not final and len(changes) < 10000:
                break
    finally:
        events.close()
        market.close()


def migrate(directory, action):
    source = directory / "market.db"
    work = directory / ".market-move"
    events = directory / "liquidations.db"
    ready = work / "ready"
    if action == "activate-ready":
        # Run only at the normal service startup boundary, without a live
        # application writer. Never start a migration or replace an active pair.
        if events.exists() or not ready.is_file():
            return
        if not all((work / name).is_file() for name in ("market.db", "liquidations.db")):
            raise RuntimeError("staging files incomplete")
        action = "finish"
    if events.exists():
        raise RuntimeError("liquidations.db already exists")
    db = connect(source)
    try:
        if action == "prepare":
            if shutil.disk_usage(directory).free < source.stat().st_size * 2:
                raise RuntimeError("insufficient working space")
            generation = secrets.token_hex(16)
            work.mkdir(mode=0o700)
            install_log(db)
            try:
                build(source, work, generation)
                replay(db, source, work, generation, False)
                ready.write_text(generation, encoding="ascii")
            except BaseException:
                remove_log(db)
                raise
            return
        generation = ready.read_text(encoding="ascii")
        replay(db, source, work, generation, action == "finish")
        if action == "catchup":
            return
        # Only called after the application has stopped. Refuse a live writer.
        if db.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchone()[0]:
            raise RuntimeError("source busy")
        if db.execute("PRAGMA journal_mode=DELETE").fetchone()[0] != "delete":
            raise RuntimeError("source still in use")
        if db.execute(f"SELECT 1 FROM {LOG} LIMIT 1").fetchone():
            raise RuntimeError("source still changing")
        remove_log(db)
    finally:
        db.close()
    for path in (source, events):
        for suffix in ("-wal", "-shm", "-journal"):
            if Path(str(path) + suffix).exists():
                raise RuntimeError("unexpected sidecar at cutover")
    # Keep the old inode until production validation. A single atomic rename
    # selects the pair; without the marker the application uses the old table.
    os.link(source, work / "previous.db")
    os.link(work / "liquidations.db", events)
    os.unlink(work / "liquidations.db")
    os.replace(work / "market.db", source)
    print("activated", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=("prepare", "catchup", "finish", "activate-ready"))
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    migrate(args.directory.resolve(), args.action)
