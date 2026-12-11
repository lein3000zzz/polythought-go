from __future__ import annotations

from datetime import date, datetime, timezone

import httpx
import pandas as pd
import pytest

from polythought import Client, PolythoughtError

from .conftest import Fake, ok, refused


def test_markets_books_and_prices(fake: Fake, client: Client) -> None:
    fake.on(
        "GET",
        "/market-data/search",
        ok({"markets": [{"id": "m-1", "question": "NYC high above 50?"}]}),
    )
    fake.on("GET", "/market-data/books", ok({"books": []}))
    fake.on(
        "GET",
        "/market-data/history/t-1",
        ok(
            {
                "tokenId": "t-1",
                "window": "1d",
                "points": [{"at": "2026-11-24T12:00:00Z", "price": "0.53"}],
            }
        ),
    )

    assert client.market.search("NYC", limit=5)[0]["id"] == "m-1"
    assert fake.calls[0].params == {"query": "NYC", "closed": "false", "limit": "5"}

    client.market.books(["t-1", "t-2"], depth=3)
    assert fake.sent("GET", "/market-data/books")[0].params == {"tokens": "t-1,t-2", "depth": "3"}

    table = client.market.history_frame("t-1", window="1d")
    assert table["price"].iloc[0] == 0.53
    assert table.index[0] == pd.Timestamp("2026-11-24T12:00:00Z")


def test_asks_a_model_waiting_long_enough(fake: Fake, client: Client) -> None:
    fake.on(
        "POST",
        "/models/temps/ask",
        ok({"answers": [{"high": 51.25}], "version": "1.2.0", "worker": "gpu-1"}),
    )

    got = client.models.ask("temps", [{"city": "NYC"}], schema={"type": "object"}, wait=60)

    assert got["answers"] == [{"high": 51.25}]
    assert fake.calls[0].body == {
        "items": [{"city": "NYC"}],
        "waitSeconds": 60,
        "schema": {"type": "object"},
    }


def _trade(at: str, price: str) -> dict[str, object]:
    return {
        "marketId": "0xabc",
        "tokenId": "t-1",
        "outcome": "Yes",
        "side": "buy",
        "price": price,
        "size": "10",
        "wallet": "0xw",
        "at": at,
        "txHash": "0xtx" + at,
    }


def _archived(complete: bool, trades: list[dict[str, object]], **more: object) -> httpx.Response:
    body: dict[str, object] = {
        "trades": trades,
        "since": "2026-01-01T00:00:00Z",
        "until": "2026-02-01T00:00:00Z",
        "complete": complete,
        "filling": not complete,
    }
    body.update(more)
    return ok(body)


ARCHIVE = "/market-data/markets/0xabc/archived-trades"


def test_trades_waits_for_the_archive_then_pages(fake: Fake, client: Client) -> None:
    fake.on(
        "GET",
        ARCHIVE,
        _archived(False, [], heldFrom="2026-01-20T00:00:00Z"),
        _archived(True, [_trade("2026-01-01T01:00:00Z", "0.5")], nextCursor="c1"),
        _archived(True, [_trade("2026-01-02T01:00:00Z", "0.6")]),
    )

    got = client.market.trades(
        "0xabc", datetime(2026, 1, 1), datetime(2026, 2, 1, tzinfo=timezone.utc), wait=120
    )

    assert [t["price"] for t in got] == ["0.5", "0.6"]

    calls = fake.sent("GET", ARCHIVE)
    assert len(calls) == 3
    assert calls[0].params == {
        "since": "2026-01-01T00:00:00Z",
        "until": "2026-02-01T00:00:00Z",
        "limit": "10000",
        "wait": "30",
    }
    assert calls[2].params == {
        "since": "2026-01-01T00:00:00Z",
        "until": "2026-02-01T00:00:00Z",
        "limit": "10000",
        "cursor": "c1",
    }


def test_trades_keeps_the_window_the_archive_served(fake: Fake, client: Client) -> None:
    fake.on(
        "GET",
        ARCHIVE,
        _archived(False, []),
        _archived(True, [], nextCursor="c1"),
        _archived(True, []),
    )

    client.market.trades("0xabc", "2026-01-01T00:00:00Z")

    for call in fake.sent("GET", ARCHIVE)[1:]:
        assert call.params["until"] == "2026-02-01T00:00:00Z", "a minute ago, as first served"


def test_trades_returns_what_is_held_once_the_wait_is_up(fake: Fake, client: Client) -> None:
    fake.on(
        "GET",
        ARCHIVE,
        _archived(False, [_trade("2026-01-25T01:00:00Z", "0.5")], heldFrom="2026-01-20T00:00:00Z"),
    )

    with pytest.warns(UserWarning, match="only from 2026-01-20T00:00:00Z: it is still reading"):
        got = client.market.trades("0xabc", "2026-01-01", date(2026, 2, 1), wait=0)

    assert len(got) == 1
    assert fake.calls[0].params == {
        "since": "2026-01-01T00:00:00Z",
        "until": "2026-02-01T00:00:00Z",
        "limit": "10000",
        "wait": "0",
    }


def test_trades_says_why_a_fill_stopped(fake: Fake, client: Client) -> None:
    fake.on("GET", ARCHIVE, _archived(False, [], filling=False, failed="the archive is full"))

    with pytest.warns(UserWarning, match="stopped short, the archive is full"):
        assert client.market.trades("0xabc", "2026-01-01T00:00:00Z") == []

    assert len(fake.calls) == 1, "no waiting on a fill that stopped"


def test_trades_frame_and_latest_trades(fake: Fake, client: Client) -> None:
    fake.on("GET", ARCHIVE, _archived(True, [_trade("2026-01-01T01:00:00Z", "0.5")]))
    fake.on("GET", "/market-data/markets/0xabc/trades", ok({"trades": [_trade("x", "0.7")]}))

    table = client.market.trades_frame("0xabc", "2026-01-01T00:00:00Z")
    assert table["price"].iloc[0] == 0.5
    assert table.index[0] == pd.Timestamp("2026-01-01T01:00:00Z")
    assert list(table.columns) == [
        "tokenId",
        "outcome",
        "side",
        "price",
        "size",
        "wallet",
        "txHash",
    ]

    assert client.market.trades("0xabc", limit=5)[0]["price"] == "0.7"
    assert fake.sent("GET", "/market-data/markets/0xabc/trades")[0].params == {"limit": "5"}


def test_trades_with_the_archive_off(fake: Fake, client: Client) -> None:
    fake.on(
        "GET",
        ARCHIVE,
        refused(403, "trade_archive_off", "the trade archive is off on this server"),
    )

    with pytest.raises(PolythoughtError) as e:
        client.market.trades("0xabc", "2026-01-01T00:00:00Z")

    assert e.value.code == "trade_archive_off"
