import json
import runpy
import sqlite3
import tempfile
import unittest
from pathlib import Path

move = runpy.run_path(str(Path(__file__).with_name("migrate-market.py")))


class TestMarketMove(unittest.TestCase):
    def test_live_migration(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            db = sqlite3.connect(directory / "market.db")
            db.executescript("""
                PRAGMA journal_mode=WAL;
                CREATE TABLE market_migrations(source_path TEXT PRIMARY KEY);
                INSERT INTO market_migrations VALUES('source');
                CREATE TABLE market_legacy_id_map(k TEXT PRIMARY KEY);
                CREATE TABLE candles(ts INTEGER PRIMARY KEY, price REAL);
                CREATE TABLE wall_events(id TEXT PRIMARY KEY);
                CREATE TABLE book_snapshots(id TEXT PRIMARY KEY);
                CREATE TABLE liquidations(id TEXT PRIMARY KEY, exchange TEXT, symbol TEXT, event_ts INTEGER);
                CREATE INDEX liquidation_time_page ON liquidations(exchange,event_ts DESC,id DESC);
                CREATE INDEX liquidation_symbol_page ON liquidations(exchange,symbol,event_ts DESC,id DESC);
                INSERT INTO liquidations VALUES('A','binance','ETHUSDT',1);
                INSERT INTO liquidations VALUES('B','binance','ETHUSDT',2);
                CREATE TABLE market_metrics(symbol TEXT, ts INTEGER, payload BLOB, PRIMARY KEY(symbol,ts));
                INSERT INTO candles VALUES(1,10.5);
            """)
            raw = json.dumps({"symbol": "ETHUSDT", "funding_rate": 0.000008, "extra": "abc" * 85}).encode()
            db.execute("INSERT INTO market_metrics VALUES('ETHUSDT',1,?)", (raw,))
            db.commit()
            move["migrate"](directory, "activate-ready")
            self.assertFalse((directory / "liquidations.db").exists())
            move["migrate"](directory, "prepare")
            db.executescript("""
                INSERT INTO candles VALUES(1,13.25) ON CONFLICT(ts) DO UPDATE SET price=excluded.price;
                DELETE FROM liquidations WHERE id='A';
                INSERT INTO liquidations VALUES('C','binance','ETHUSDT',3);
            """)
            move["migrate"](directory, "catchup")
            db.execute("UPDATE market_metrics SET payload=?", (move["pack"](raw + b' '),))
            db.execute("DELETE FROM liquidations WHERE id='B'")
            db.commit()
            db.close()
            move["migrate"](directory, "activate-ready")
            move["migrate"](directory, "activate-ready")
            db = sqlite3.connect(directory / "market.db")
            self.assertEqual(db.execute("SELECT price FROM candles").fetchone()[0], 13.25)
            self.assertIsNone(db.execute("SELECT 1 FROM sqlite_master WHERE name='liquidations'").fetchone())
            blob = db.execute("SELECT payload FROM market_metrics").fetchone()[0]
            self.assertEqual(blob[0], 1)
            self.assertEqual(move["unpack"](blob), raw + b' ')
            generation = db.execute("SELECT generation FROM market_liquidation_split").fetchone()
            db.close()
            db = sqlite3.connect(directory / "liquidations.db")
            self.assertEqual(db.execute("SELECT id FROM liquidations").fetchall(), [('C',)])
            self.assertEqual(db.execute("SELECT generation FROM liquidation_generation").fetchone(), generation)
            for name in ("liquidation_time_page", "liquidation_symbol_page"):
                self.assertFalse(any(r[3] for r in db.execute(f"PRAGMA index_xinfo({name})")))
            db.close()


if __name__ == "__main__":
    unittest.main()
