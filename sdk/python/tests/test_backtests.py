from __future__ import annotations

from datetime import date, datetime, timezone
from typing import Any

import httpx
import pandas as pd
import pytest

from polythought import Client, PolythoughtError

from .conftest import Fake, ok, refused

WF = "/workflows/wf-1/backtests"
BT = WF + "/b1"


def _backtest(status: str, percent: int = 0) -> dict[str, Any]:
    return {
        "id": "b1",
        "workflowId": "wf-1",
        "workflowName": "Rain buyer",
        "workflowVersion": 3,
        "from": "2026-06-01T00:00:00Z",
        "to": "2026-06-08T00:00:00Z",
        "cash": "500",
        "status": status,
        "createdAt": "2026-06-10T12:00:00Z",
        "progress": {"percent": percent, "runs": 0},
    }


def _csv(text: str) -> httpx.Response:
    return httpx.Response(200, text=text, headers={"Content-Type": "text/csv; charset=utf-8"})


def test_starts_a_backtest_of_a_period(fake: Fake, client: Client) -> None:
    fake.on("POST", WF, ok(_backtest("queued"), 202))

    got = client.backtests.start(
        "wf-1", date(2026, 6, 1), datetime(2026, 6, 8, tzinfo=timezone.utc), cash=500, version=3
    )

    assert got["status"] == "queued"
    assert fake.calls[0].body == {
        "from": "2026-06-01T00:00:00Z",
        "to": "2026-06-08T00:00:00Z",
        "cash": "500",
        "version": 3,
    }

    client.backtests.start("wf-1", "2026-06-01", "2026-06-02")
    assert fake.calls[1].body == {"from": "2026-06-01T00:00:00Z", "to": "2026-06-02T00:00:00Z"}


def test_says_why_a_backtest_did_not_start(fake: Fake, client: Client) -> None:
    fake.on(
        "POST",
        WF,
        refused(400, "not_backtestable", 'HTTP request "Fetch" cannot see the past as it was'),
    )

    with pytest.raises(PolythoughtError) as e:
        client.backtests.start("wf-1", "2026-06-01", "2026-06-02")

    assert e.value.code == "not_backtestable"
    assert "Fetch" in e.value.message


def test_waits_for_the_end_saying_how_far_it_came(fake: Fake, client: Client) -> None:
    fake.on(
        "GET",
        BT,
        ok(_backtest("queued")),
        ok(_backtest("running", 40)),
        ok(_backtest("succeeded", 100)),
    )

    seen: list[int] = []
    got = client.backtests.wait(
        _backtest("queued"), poll=0, progress=lambda b: seen.append(b["progress"]["percent"])
    )

    assert got["status"] == "succeeded"
    assert seen == [0, 40, 100]
    assert len(fake.sent("GET", BT)) == 3


def test_a_wait_that_runs_out_says_how_far_it_came(fake: Fake, client: Client) -> None:
    fake.on("GET", BT, ok(_backtest("running", 40)))

    with pytest.raises(TimeoutError, match="running, 40% through"):
        client.backtests.wait("b1", workflow="wf-1", timeout=0)


def test_an_id_alone_needs_its_workflow(client: Client) -> None:
    with pytest.raises(ValueError, match="pass workflow="):
        client.backtests.get("b1")


def test_reads_the_report_and_lists_backtests(fake: Fake, client: Client) -> None:
    fake.on("GET", BT + "/report", ok({"backtest": _backtest("succeeded", 100), "equity": []}))
    fake.on("GET", "/backtests", ok({"backtests": [_backtest("succeeded")], "nextCursor": "c1"}))
    fake.on("GET", WF, ok({"backtests": [_backtest("succeeded")]}))

    assert client.backtests.report("b1", workflow="wf-1")["backtest"]["id"] == "b1"

    assert len(client.backtests.list(limit=1)) == 1
    assert fake.sent("GET", "/backtests")[0].params == {"limit": "1"}

    assert len(client.backtests.list(workflow="wf-1")) == 1
    assert fake.sent("GET", WF)[0].params == {"limit": "100"}


def test_lists_runs_by_outcome_and_time(fake: Fake, client: Client) -> None:
    fake.on("GET", BT + "/runs", ok({"executions": [{"id": "run-1", "status": "failed"}]}))

    runs = client.backtests.runs(_backtest("succeeded"), outcome="failed", since="2026-06-02")

    assert runs[0]["id"] == "run-1"
    assert fake.calls[0].params == {
        "outcome": "failed",
        "from": "2026-06-02T00:00:00Z",
        "limit": "100",
    }


def test_compares_two(fake: Fake, client: Client) -> None:
    fake.on("GET", "/backtests/compare", ok({"a": {}, "b": {}, "differences": []}))

    client.backtests.compare(_backtest("succeeded"), "b2")

    assert fake.calls[0].params == {"a": "b1", "b": "b2"}


def test_cancels_and_saves_as_a_dataset(fake: Fake, client: Client) -> None:
    fake.on("POST", BT + "/cancel", ok(_backtest("cancelled")))
    fake.on("POST", BT + "/dataset", ok({"name": "rain-trades", "rows": 3}, 201))

    assert client.backtests.cancel("b1", workflow="wf-1")["status"] == "cancelled"

    saved = client.backtests.save_dataset(_backtest("succeeded"), "trades", "rain-trades")
    assert saved["name"] == "rain-trades"
    assert fake.sent("POST", BT + "/dataset")[0].body == {"table": "trades", "name": "rain-trades"}


TRADES = (
    "opened,closed,closed_by,open,market,question,outcome,token_id,bought,sold,cost,"
    "proceeds,fees,held,value,pnl\n"
    "2026-06-01T00:02:00Z,2026-06-05T12:00:00Z,payout,false,m1,Will it rain?,Yes,t1,"
    "10,10,4.5,10,0.05,0,0,5.5\n"
    "2026-06-02T00:02:00Z,,,true,m2,'=HYPERLINK(1),Up,t2,10,0,3.1,0,0.03,10,3.5,0.4\n"
)

EQUITY = (
    "at,cash,equity,normalized\n"
    "2026-06-01T00:00:00Z,500,500,1\n"
    "2026-06-01T01:00:00Z,495.5,500.5,1.001\n"
)

ORDERS = (
    "at,node,run_id,market,question,outcome,token_id,side,type,price,shares,dollars,status,"
    "filled_shares,filled_dollars,fees,reason,trader,trader_label,order_id\n"
    "2026-06-01T00:00:00Z,buy,run-1,m1,Will it rain?,Yes,t1,BUY,FOK,0.5,10,,filled,10,4.5,"
    "0.05,,,,o1\n"
)


def test_tables_as_rows(fake: Fake, client: Client) -> None:
    fake.on("GET", BT + "/csv/trades", _csv(TRADES))

    rows = client.backtests.trades("b1", workflow="wf-1")

    assert len(rows) == 2
    assert rows[0]["pnl"] == "5.5"
    assert rows[0]["closed_by"] == "payout"
    assert rows[1]["closed"] is None, "an empty cell is none"
    assert rows[1]["question"] == "=HYPERLINK(1)", (
        "kept from spreadsheets in the CSV, as it was here"
    )


def test_tables_as_frames(fake: Fake, client: Client) -> None:
    fake.on("GET", BT + "/csv/trades", _csv(TRADES))
    fake.on("GET", BT + "/csv/equity", _csv(EQUITY))
    fake.on("GET", BT + "/csv/orders", _csv(ORDERS))

    bt = _backtest("succeeded")

    trades = client.backtests.trades_frame(bt)
    assert trades["pnl"].sum() == pytest.approx(5.9)
    assert trades["open"].tolist() == [False, True]
    assert trades["opened"].iloc[0] == pd.Timestamp("2026-06-01T00:02:00Z")
    assert pd.isna(trades["closed"].iloc[1])

    equity = client.backtests.equity_frame(bt)
    assert equity.index[1] == pd.Timestamp("2026-06-01T01:00:00Z")
    assert equity["normalized"].iloc[1] == pytest.approx(1.001)

    orders = client.backtests.orders_frame(bt)
    assert orders["filled_dollars"].iloc[0] == pytest.approx(4.5)
    assert orders["side"].iloc[0] == "BUY"
    assert pd.isna(orders["dollars"].iloc[0])


def test_an_empty_table_keeps_its_columns(fake: Fake, client: Client) -> None:
    fake.on("GET", BT + "/csv/trades", _csv(TRADES.split("\n")[0] + "\n"))

    trades = client.backtests.trades_frame("b1", workflow="wf-1")

    assert trades.empty
    assert "pnl" in trades.columns
